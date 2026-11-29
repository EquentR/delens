package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/store"
)

// configCmd 处理 `config import|export`（ADR-0008）：阶段一唯一的配置写入入口。
// 子命令与服务共用同一套仓库层与校验，不绕过校验直接写表。
func configCmd(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("config 需要指定动作（可用：import、export）")
	}
	action, args := args[0], args[1:]
	switch action {
	case "import":
		return configImport(ctx, args, env, stderr)
	case "export":
		return configExport(ctx, args, env, stdout, stderr)
	default:
		return fmt.Errorf("未知的 config 动作 %q（可用：import、export）", action)
	}
}

// parseInterspersed 解析标志，允许标志出现在位置参数之前或之后；返回位置参数。
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, fmt.Errorf("命令行参数错误：%w", err)
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return positional, nil
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
}

// openConfigStore 按环境变量连接数据库并迁移到最新版本：
// 导入是写入路径，自动迁移使 CLI 无需先手动执行 migrate。
func openConfigStore(ctx context.Context, env map[string]string) (*store.Store, error) {
	cfg, err := config.Load(env, nil)
	if err != nil {
		return nil, err
	}
	if cfg.DatabaseURL == "" {
		return nil, errors.New("config 子命令需要配置 DELENS_DATABASE_URL")
	}
	st, err := store.Open(ctx, store.Config{DatabaseURL: cfg.DatabaseURL, MaxConns: cfg.DBMaxConns})
	if err != nil {
		return nil, err
	}
	if err := store.MigrateUp(ctx, st); err != nil {
		st.Close()
		return nil, fmt.Errorf("启动迁移失败：%w", err)
	}
	return st, nil
}

// configImport 实现 `config import <file.json> [--prune] [--dry-run]`：
// 解析与校验（全部问题一次列出）→ 单个事务内写入 → 同一事务内发出变更通知。
// 任何问题都使整个导入不写入任何内容。
func configImport(ctx context.Context, args []string, env map[string]string, stderr io.Writer) error {
	fs := flag.NewFlagSet("config import", flag.ContinueOnError)
	prune := fs.Bool("prune", false, "整体替换文件中出现的各节：删除库中不在文件里的条目（默认只新增与更新）")
	dryRun := fs.Bool("dry-run", false, "只校验，不连接数据库也不写入")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("用法：config import <file.json> [--prune] [--dry-run]（需要且仅需要一个导入文件）")
	}

	data, err := readLimited(pos[0], store.MaxConfigFileBytes)
	if err != nil {
		return err
	}
	doc, problems := store.ParseConfigFile(data)
	if len(problems) > 0 {
		return reportProblems(stderr, "导入文件格式有问题", problems)
	}
	if verr := store.ValidateConfig(doc.Set); verr != nil {
		return reportProblems(stderr, "导入文件未通过校验", verr.Problems())
	}
	counts := fmt.Sprintf("规则 %d、分类 %d、问题档案 %d", len(doc.Set.Rules), len(doc.Set.Categories), len(doc.Set.Profiles))
	if *dryRun {
		fmt.Fprintf(stderr, "校验通过（dry-run，未写入）：%s\n", counts)
		return nil
	}

	st, err := openConfigStore(ctx, env)
	if err != nil {
		return err
	}
	defer st.Close()

	opts := store.ApplyOptions{
		PruneRules:      *prune && doc.HasRules,
		PruneCategories: *prune && doc.HasCategories,
		PruneProfiles:   *prune && doc.HasProfiles,
	}
	sum, err := store.NewConfigStore(st).Apply(ctx, doc.Set, opts)
	if err != nil {
		var verr *store.ConfigValidationError
		if errors.As(err, &verr) {
			return reportProblems(stderr, "导入文件未通过校验", verr.Problems())
		}
		return fmt.Errorf("写入失败，未写入任何内容：%w", err)
	}
	fmt.Fprintf(stderr, "导入完成（配置版本 %d）：文件含 %s\n", sum.Version, counts)
	fmt.Fprintf(stderr, "  规则：新增或修改 %d、删除 %d\n", sum.Rules.Changed, sum.Rules.Deleted)
	fmt.Fprintf(stderr, "  分类：新增或修改 %d、删除 %d\n", sum.Categories.Changed, sum.Categories.Deleted)
	fmt.Fprintf(stderr, "  问题档案：新增或修改 %d、删除 %d\n", sum.Profiles.Changed, sum.Profiles.Deleted)
	fmt.Fprintln(stderr, "运行中的实例会通过热更新载入新配置。")
	return nil
}

// configExport 实现 `config export [--output <file>]`：把当前全部配置导出为导入文件格式。
// 默认写到标准输出；Windows PowerShell 的重定向可能改变编码，建议使用 --output。
func configExport(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("config export", flag.ContinueOnError)
	var output string
	fs.StringVar(&output, "output", "", "写入指定文件（UTF-8、LF），缺省写到标准输出")
	fs.StringVar(&output, "o", "", "同 --output")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return errors.New("用法：config export [--output <file>]")
	}

	st, err := openConfigStore(ctx, env)
	if err != nil {
		return err
	}
	defer st.Close()
	state, err := store.NewConfigStore(st).Export(ctx)
	if err != nil {
		return err
	}
	data, err := store.MarshalConfigFile(state.Config)
	if err != nil {
		return err
	}
	if output == "" {
		_, err = stdout.Write(data)
		return err
	}
	if err := os.WriteFile(output, data, 0o644); err != nil {
		return fmt.Errorf("写入导出文件失败：%w", err)
	}
	fmt.Fprintf(stderr, "已导出（配置版本 %d）：规则 %d、分类 %d、问题档案 %d → %s\n",
		state.Version, len(state.Config.Rules), len(state.Config.Categories), len(state.Config.Profiles), output)
	return nil
}

// readLimited 读取文件，超过 limit 字节时拒绝。
func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("读取导入文件失败：%w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("读取导入文件失败：%w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("导入文件超过 %d 字节上限", limit)
	}
	return data, nil
}

// reportProblems 把全部问题逐行写到 stderr 并返回表明未写入任何内容的错误。
func reportProblems(stderr io.Writer, title string, problems []string) error {
	fmt.Fprintf(stderr, "%s（共 %d 个问题）：\n", title, len(problems))
	for _, p := range problems {
		fmt.Fprintf(stderr, "  - %s\n", p)
	}
	return fmt.Errorf("%s，共 %d 个问题；未写入任何内容", title, len(problems))
}
