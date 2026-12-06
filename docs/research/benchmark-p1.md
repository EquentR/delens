# P1-6 规模化基准测试与规则匹配优化报告

> **实测口径与保留项说明（I-07 / I-05 / I-01）**
>
> - 以下数据均在本机 Linux 环境上使用合成混合中英文请求体、合成规则集（100/300/1000 关键词 + 20 正则 + 30 白名单）与内存假上游（零网络 I/O）测得，热更新与审计写入使用本地 Docker PostgreSQL 16 容器。
> - **未覆盖真实外部网络与真实决策上游推理延迟**，也不构成跨硬件/生产流量的对外 SLA 承诺；当 64 KiB 请求同时命中白名单与多条需全量回扫的 `regex` 规则时，RE2 `FindAllStringIndex` 仍占主导耗时（约 6.74 ms）。
> - 本报告同样不替代阶段二关于审计分区、TTL 清理与极端磁盘故障恢复的研究结论（I-05）。

---

## 1. 测试环境与方法

| 项目 | 值 |
|---|---|
| 操作系统 / 架构 | `linux / amd64` |
| CPU | `Intel(R) Core(TM) i5-10500 CPU @ 3.10GHz`（12 线程） |
| Go 版本 | Go 1.26 |
| 数据库（集成基准） | Docker `postgres:16`（本地 loopback） |
| 规则基准载荷 | 短文本 512 B、中文本 4 KiB、最大抽取文本 64 KiB（`BenchmarkFullPathP1` 的 `64k` 子用例使用 63 KiB 正文以预留结构化元数据键，避免触发 64 KiB 截断从而覆盖真实短路路径） |
| 全链路基准配置 | 300 关键词 + 20 RE2 正则 + 30 白名单 + 5 个默认注入自定义分类（2 binary / 2 categorical / 1 ordinal） |
| 基准代码位置 | `internal/benchmark/p1_bench_test.go`、`internal/benchmark/integration_bench_test.go` |

---

## 2. 瓶颈定位（优化前基线剖析）

在未优化基线版本上对 `BenchmarkRulesScale/kw300/64k/miss` 采样 CPU Profile（`-cpuprofile`）后，发现主要瓶颈有三处：

1. **逐条正则全量扫描（`regexp.(*machine).match`，占 83.19% CPU）**：20 条正则在未命中文本上各自从头至尾线性运行 RE2 NFA；
2. **逐条关键词 `strings.Index` 扫描（`literalOccurrences`，占 15.13% CPU）**：规则数由 100 增至 1000 时，匹配耗时呈线性退化（64 KiB 下纯关键词从 2.91 ms 升至 16.91 ms）；
3. **无条件 `omap` 预分配（`fold`，每次 64 KiB 调用分配约 336 KiB）**：即使混合中英文文本未发生任何 Unicode 字节长度变化，`fold()` 仍预分配 `(len(s)+1)*4` 字节的 `omap []int32` 与构建器并在最后丢弃。

---

## 3. 优化方案（详见 ADR-0006 附录 E）

1. **字节等价类预乘 DFA（`internal/rules/ac.go`）**：将白名单、关键词与正则必含字面量统一编译进单一只读 Aho-Corasick DFA（`uint32` 预乘状态偏移 + `acMatchFlag` 高位标志），直接按字节索引只读扫描 Go `string`，消除 `[]byte` 拷贝与每次匹配堆分配，实现 $O(N_{\text{text}})$ 复杂度；
2. **`fold()` 零分配快速路径**：仅在遇到首处需要大小写折叠的字节/字符时才延迟构造 `strings.Builder`，仅在发生罕见 Unicode 字节长度变化（如 `K`/`ſ`）时才延迟构造 `omap`；
3. **基于 `regexp/syntax` 的保守必含字面量预过滤**：从正则 AST 提取严格必含的折叠字面量（支持 `OpCapture`、`OpConcat`、`OpPlus`、`OpRepeat(Min>=1)` 与全分支必含字面量的 `OpAlternate`，且对 `FoldCase` 校验 `SimpleFold` 等价类与 `foldRune` 一致性），在统一 AC 扫描时顺带判定正则是否可能命中；任何不满足条件或含非法 UTF-8 字节的输入均自动安全回退全量正则匹配。

---

## 4. 优化前后实测对比

### 4.1 规则构建开销（`BenchmarkRulesBuild`）

| 规则规模 | 优化前均值 / 分配 | 优化后均值 / 分配 | 说明 |
|---|---|---|---|
| `kw100 + re20 + allow30` | `211.1 us` / `285 KB` | `609.9 us` / `870 KB` | 仍远低于毫秒级 |
| `kw300 + re20 + allow30` | `309.1 us` / `440 KB` | `946.5 us` / `1.47 MB` | 热更新周期内单次 < 1 ms |
| `kw1000 + re20 + allow30` | `637.1 us` / `818 KB` | `1.99 ms` / `3.34 MB` | 仅在配置热更新时执行一次 |

### 4.2 纯关键词 + 白名单规模匹配（`BenchmarkRulesScale_KeywordsOnly`，0 正则）

| 用例 | 优化前均值（`p99`） | 优化后均值（`p99`） | 加速比 |
|---|---|---|---|
| `kw100 / 512b / miss` | `25.13 us` (`42.03 us`) | `4.89 us` (`8.21 us`) | `5.1x` |
| `kw300 / 4k / miss` | `371.5 us` (`428.1 us`) | `38.25 us` (`45.91 us`) | `9.7x` |
| `kw300 / 64k / miss` | `6,081 us` (`6,678 us`) | `590.3 us` (`807.0 us`) | `10.3x` |
| `kw1000 / 64k / miss` | `16,912 us` (`17,750 us`) | `591.2 us` (`839.5 us`) | `28.6x` |
| `kw1000 / 64k / hit` | `16,874 us` (`17,490 us`) | `592.0 us` (`849.0 us`) | `28.5x` |

优化后从 100 到 1000 关键词在相同文本长度下的耗时几乎完全持平（`588–596 us @ 64 KiB`），内存分配从 `336 KB / op`（`2 allocs/op`）降至 `65.5 KB / op`（`1 alloc/op`，即折叠缓冲区本身，`slices.SortFunc` 消除栈缓冲逃逸）。

### 4.3 混合规则匹配（`BenchmarkRulesScale`，含 20 正则 + 30 白名单）

| 用例 | 优化前均值（`p99`） | 优化后均值（`p99`） | 加速比 |
|---|---|---|---|
| `kw100 / 4k / miss` | `1,691 us` (`1,786 us`) | `37.48 us` (`56.13 us`) | `45.1x` |
| `kw300 / 512b / miss` | `235.5 us` (`283.5 us`) | `4.87 us` (`7.72 us`) | `48.4x` |
| `kw300 / 4k / miss` | `1,886 us` (`2,149 us`) | `37.52 us` (`60.17 us`) | `50.3x` |
| `kw300 / 64k / miss` | `35,546 us` (`36,629 us`) | `595.7 us` (`851.8 us`) | `59.7x` |
| `kw1000 / 64k / miss` | `46,506 us` (`47,782 us`) | `588.0 us` (`783.1 us`) | `79.1x` |
| `kw300 / 4k / hit` | `1,885 us` (`2,095 us`) | `379.9 us` (`446.0 us`) | `5.0x` |
| `kw300 / 64k / hit` | `35,551 us` (`36,387 us`) | `6,736 us` (`7,050 us`) | `5.3x` |

### 4.4 全链路网关编排（`BenchmarkFullPathP1`，300 关键词 + 20 正则 + 30 白名单 + 5 注入分类）

| 协议 / 模式 / 载荷 / 路径 | 优化前均值 | 优化后均值 | 说明 |
|---|---|---|---|
| `systemone / append / 512b / miss_bypass` | `398.9 us` | `153.5 us` | 含 JSON 解码、抽取、匹配、短路组装与审计事件构造 |
| `systemone / append / 4k / miss_bypass` | `2,194 us` | `325.9 us` | 优化后 < 0.35 ms |
| `systemone / append / 64k / miss_bypass` | `38.35 ms` | `2.68 ms` | 63 KiB 正文；剩余耗时主要为 `systemone` `encoding/json` 解析 |
| `systemone / append / 4k / hit_upstream` | `2,712 us` | `1,686 us` | 含 5 个分类注入计划与响应解析/剥离/回填 |
| `decisions / append / 512b / miss_bypass` | `317.7 us` | `94.5 us` | — |
| `decisions / append / 4k / miss_bypass` | `2,049 us` | `202.3 us` | 优化后 ~0.20 ms |
| `decisions / append / 64k / miss_bypass` | `36.98 ms` | `2.12 ms` | 63 KiB 正文 |
| `decisions / replace / 4k / miss_bypass` | `2,046 us` | `204.1 us` | — |
| `decisions / replace / 4k / hit_upstream` | `2,709 us` | `1,204 us` | 含目标题移除、5 分类注入与响应合成 |

### 4.5 PostgreSQL 16 热更新与审计写入基线

| 基准项 | 优化前 | 优化后 | 实测吞吐 / 分位延迟 |
|---|---|---|---|
| `PGHotReload_300Rules5Cats / Load_And_TryReplace` | `1.98 ms`（`p99=2.30 ms`） | `2.74 ms`（`p99=3.05 ms`） | +0.76 ms 来自 DFA 构建，远小于 500 ms 目标 |
| `PGHotReload_300Rules5Cats / Apply_Notify_EndToEnd`（`CoalesceWindow=20ms`） | `50.43 ms`（`p99=52.1 ms`） | `55.34 ms`（`p99=57.8 ms`） | 包含事务写入、`NOTIFY`、合并窗口、重载与原子切换 |
| `AuditWritePG / GormSink_Batch100` | `2.97 ms / batch` | — | **`33,626 events/s`**（单批 100 条） |
| `AuditWritePG / GormSink_Batch500` | `10.77 ms / batch` | — | **`46,406 events/s`**（单批 500 条） |
| `AuditWritePG / AsyncWriter_1000Events`（`BatchSize=100`） | `31.70 ms / 1000 events` | — | **`31,544 events/s`**，QueueDropped=0，WriteDropped=0 |
