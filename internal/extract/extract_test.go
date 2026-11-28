package extract_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/extract"
)

func parse(t testing.TB, js string) any {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal([]byte(js), &v))
	return v
}

func opts() extract.Options {
	return extract.Options{MaxDepth: 16, MaxBytes: 64 * 1024}
}

func TestExtract_基本抽取(t *testing.T) {
	cases := []struct {
		name string
		json string
		want string
	}{
		{"根为字符串", `"你好"`, "你好"},
		{"数组保持顺序", `["b","a","c"]`, "b\na\nc"},
		{"对象键按字典序遍历", `{"z":"3","a":"1","m":"2"}`, "1\n2\n3"},
		{"嵌套对象与数组混合", `{"b":["x",{"k":"y"}],"a":"w"}`, "w\nx\ny"},
		{"数字布尔null与键名不抽取", `{"secretKey":123,"flag":true,"nothing":null,"t":"仅此"}`, "仅此"},
		{"空字符串被跳过且不产生多余分隔符", `["a","","b"]`, "a\nb"},
		{"空数组与空对象", `[[],{},"x"]`, "x"},
		{"根为数字", `42`, ""},
		{"根为null", `null`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := extract.Extract(parse(t, tc.json), opts())
			assert.Equal(t, tc.want, res.Text)
			assert.False(t, res.DepthTruncated)
			assert.False(t, res.ByteTruncated)
			assert.Equal(t, len(tc.want), res.ScannedBytes)
		})
	}
}

func TestExtract_nil输入(t *testing.T) {
	res := extract.Extract(nil, opts())
	assert.Equal(t, "", res.Text)
	assert.False(t, res.DepthTruncated)
}

func TestExtract_跳过键整棵子树被忽略(t *testing.T) {
	o := opts()
	o.SkipKeys = map[string]struct{}{"role": {}, "meta": {}}
	res := extract.Extract(parse(t, `{"role":"user","meta":{"deep":"skipme"},"content":"保留"}`), o)
	assert.Equal(t, "保留", res.Text)
}

func TestExtract_深度边界(t *testing.T) {
	nest := func(levels int, leaf string) string {
		return strings.Repeat("[", levels) + `"` + leaf + `"` + strings.Repeat("]", levels)
	}
	// MaxDepth=16：根值深度为 0，第 16 层数组内的字符串深度为 16，可抽取。
	res := extract.Extract(parse(t, nest(16, "ok")), opts())
	assert.Equal(t, "ok", res.Text)
	assert.False(t, res.DepthTruncated)

	// 再嵌套一层，字符串深度 17，被忽略并置位。
	res = extract.Extract(parse(t, nest(17, "too-deep")), opts())
	assert.Equal(t, "", res.Text)
	assert.True(t, res.DepthTruncated)
}

func TestExtract_深度截断不影响同级其他内容(t *testing.T) {
	o := extract.Options{MaxDepth: 2, MaxBytes: 1024}
	res := extract.Extract(parse(t, `{"a":[["deep"]],"b":"shallow"}`), o)
	assert.Equal(t, "shallow", res.Text)
	assert.True(t, res.DepthTruncated)
}

func TestExtract_字节边界(t *testing.T) {
	o := extract.Options{MaxDepth: 16, MaxBytes: 5}

	// 恰好 5 字节：不算截断。
	res := extract.Extract(parse(t, `"abcde"`), o)
	assert.Equal(t, "abcde", res.Text)
	assert.False(t, res.ByteTruncated)

	// 超出 1 字节：截断到 5 字节。
	res = extract.Extract(parse(t, `"abcdef"`), o)
	assert.Equal(t, "abcde", res.Text)
	assert.True(t, res.ByteTruncated)
	assert.Equal(t, 5, res.ScannedBytes)

	// 分隔符也计入字节："ab" + "\n" 占 3 字节，第二个片段只放得下 2 字节。
	res = extract.Extract(parse(t, `["ab","cdef"]`), o)
	assert.Equal(t, "ab\ncd", res.Text)
	assert.True(t, res.ByteTruncated)

	// 文本恰好填满且后面还有内容时视为截断。
	res = extract.Extract(parse(t, `["abcde","f"]`), o)
	assert.Equal(t, "abcde", res.Text)
	assert.True(t, res.ByteTruncated)
}

func TestExtract_截断发生在UTF8字符边界(t *testing.T) {
	o := extract.Options{MaxDepth: 16, MaxBytes: 4}
	res := extract.Extract(parse(t, `"你好"`), o) // 每个汉字 3 字节
	assert.Equal(t, "你", res.Text)
	assert.True(t, res.ByteTruncated)
	assert.True(t, utf8.ValidString(res.Text))
	assert.Equal(t, 3, res.ScannedBytes)
}

func TestExtract_输出具有确定性(t *testing.T) {
	v := parse(t, `{"k1":"a","k2":"b","k3":{"x":"c","y":"d"},"k4":["e","f"],"k5":"g","k6":"h"}`)
	want := "a\nb\nc\nd\ne\nf\ng\nh"
	for i := 0; i < 50; i++ {
		assert.Equal(t, want, extract.Extract(v, opts()).Text)
	}
}

func TestExtract_超大数组不超出字节上限(t *testing.T) {
	items := make([]any, 200000)
	for i := range items {
		items[i] = "xxxxxxxxxx"
	}
	res := extract.Extract(items, opts())
	assert.LessOrEqual(t, len(res.Text), 64*1024)
	assert.True(t, res.ByteTruncated)
}

func TestExtract_零值选项使用规格默认值(t *testing.T) {
	res := extract.Extract(parse(t, `"ok"`), extract.Options{})
	assert.Equal(t, "ok", res.Text)

	long := strings.Repeat("a", 64*1024+10)
	res = extract.Extract(long, extract.Options{})
	assert.Equal(t, 64*1024, len(res.Text))
	assert.True(t, res.ByteTruncated)
}

func FuzzExtract(f *testing.F) {
	f.Add(`{"a":["b",{"c":"你好"}],"d":1}`, 3, 8)
	f.Add(`[[[[["x"]]]]]`, 2, 100)
	f.Add(`"😀😀😀"`, 5, 5)
	f.Fuzz(func(t *testing.T, js string, depth, maxBytes int) {
		var v any
		if json.Unmarshal([]byte(js), &v) != nil {
			return
		}
		if depth < 1 || depth > 64 || maxBytes < 1 || maxBytes > 1<<16 {
			return
		}
		res := extract.Extract(v, extract.Options{MaxDepth: depth, MaxBytes: maxBytes})
		if len(res.Text) > maxBytes {
			t.Fatalf("输出 %d 字节超过上限 %d", len(res.Text), maxBytes)
		}
		if !utf8.ValidString(res.Text) {
			t.Fatalf("输出不是合法 UTF-8: %q", res.Text)
		}
		if res.ScannedBytes != len(res.Text) {
			t.Fatalf("ScannedBytes=%d 与输出长度 %d 不一致", res.ScannedBytes, len(res.Text))
		}
	})
}

func BenchmarkExtract(b *testing.B) {
	// 合成数据，仅作基准脚手架，不代表真实流量规模（I-07）。
	items := make([]any, 200)
	for i := range items {
		items[i] = map[string]any{"role": "user", "content": strings.Repeat("合成文本 synthetic ", 10)}
	}
	v := map[string]any{"messages": items}
	o := extract.Options{MaxDepth: 16, MaxBytes: 64 * 1024, SkipKeys: map[string]struct{}{"role": {}}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = extract.Extract(v, o)
	}
}
