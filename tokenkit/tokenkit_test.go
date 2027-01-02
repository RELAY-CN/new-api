package tokenkit

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tiktoken-go/tokenizer/codec"
)

func TestModelFamily(t *testing.T) {
	for _, tc := range []struct {
		model  string
		family Family
	}{
		{"claude-3-5-sonnet-20240620", FamilyClaude},
		{"claude-sonnet-4-20250514", FamilyClaude},
		{"claude-sonnet-4-5-20250929", FamilyClaude},
		{"claude-haiku-4-5", FamilyClaude},
		{"claude-sonnet-4-6", FamilyClaude},
		// Claude Opus 4.7 introduced the tokenizer every later Claude model uses.
		{"claude-opus-4-7", FamilyClaude47},
		{"claude-opus-4-7@20260416", FamilyClaude47},
		{"us.anthropic.claude-opus-4-7-v1:0", FamilyClaude47},
		{"claude-sonnet-5", FamilyClaude47},
		{"claude-fable-5-1", FamilyClaude47},
		{"Claude-Opus-5-5", FamilyClaude47},
		{"claude-mythos-preview", FamilyClaude47},
		{"gemini-3.7-flash", FamilyGemini},
		{"gpt-5.6-sol", FamilyOpenAI},
		{"gpt-6-astra", FamilyOpenAI},
		{"o3-mini", FamilyOpenAI},
		{"deepseek-v4", FamilyUnknown},
	} {
		assert.Equal(t, tc.family, ModelFamily(tc.model), tc.model)
	}
}

func TestEstimateUsesFamilyWeights(t *testing.T) {
	const text = "func main() {\n\tfmt.Println(\"统计 token\", 42)\n}\nSee https://example.com/a?b=1"
	require.NotEqual(t, EstimateFamily(FamilyClaude, text), EstimateFamily(FamilyClaude47, text))

	assert.Equal(t, EstimateFamily(FamilyClaude, text), Estimate("claude-haiku-4-5", text))
	assert.Equal(t, EstimateFamily(FamilyClaude47, text), Estimate("claude-sonnet-5", text))
	assert.Equal(t, EstimateFamily(FamilyUnknown, text), Estimate("deepseek-v4", text))
	assert.Equal(t, EstimateFamily(FamilyUnknown, text), EstimateFamily("other", text))
	assert.Zero(t, Estimate("claude-sonnet-5", ""))
}

func TestEstimateFamilyPreservesFeatureOrder(t *testing.T) {
	const mixed = "aA12\t中，한글 カナ\nπ∑⁰²①@a?:/#=🙂\r\n\u3000"
	longText := strings.Repeat("한🌏🙂！aBC42@a\n?", 100)
	for _, tc := range []struct {
		family Family
		mixed  int
		long   int
	}{
		{FamilyClaude, 32, 1601},
		{FamilyClaude47, 38, 1796},
		{FamilyGemini, 28, 1302},
		{FamilyOpenAI, 26, 1288},
		{FamilyUnknown, 26, 1258},
	} {
		assert.Equal(t, tc.mixed, EstimateFamily(tc.family, mixed), tc.family)
		assert.Equal(t, tc.long, EstimateFamily(tc.family, longText), tc.family)
	}
	// 逐字符累加 1.4 两百次后略大于 280，改成按类别相乘会改变向上取整的结果。
	assert.Equal(t, 281, EstimateFamily(FamilyClaude47, strings.Repeat("中", 200)))
	assert.Equal(t, 8, EstimateFamily(FamilyClaude47, "x\xff\xfe\xf0\x80\x80Z"))
}

func TestEstimateSymbolWeights(t *testing.T) {
	for _, tc := range []struct {
		text string
		want int
	}{
		{"∀⋿⨀⫿", 11},
		{"±×÷¬°′″‴", 22},
		{"⁺⁻⁼⁽⁾₊₋₌₍₎", 27},
		{"/:?&=;#%", 8},
		{"!.,_¡§¶¿", 4},
		// 字母和数字按连续片段计数，即使它们也属于数学符号范围。
		{"ⁿ𝐀²³₀𝟎", 3},
	} {
		assert.Equal(t, tc.want, EstimateFamily(FamilyUnknown, tc.text), tc.text)
	}
}

func BenchmarkEstimateFamily(b *testing.B) {
	for _, tc := range []struct{ name, text string }{
		{"code", "func main() {\n\tfmt.Println(\"统计 token\", 42)\n}\n"},
		{"URL", "https://example.com/a?b=1&c=2#section;value=50%"},
		{"math", "∑∫∂√∞≤≥≠≈±×÷∈∉⊂⊃∪∩∀∃°′″⁺⁻₊₋"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			text := strings.Repeat(tc.text, 64)
			b.SetBytes(int64(len(text)))
			for b.Loop() {
				EstimateFamily(FamilyClaude47, text)
			}
		})
	}
}

func TestCountUsesTiktokenForOpenAIModels(t *testing.T) {
	const text = "大语言模型按 token 计费；Large language models bill by token. 🙂"
	o200k, _ := codec.NewO200kBase().Count(text)
	cl100k, _ := codec.NewCl100kBase().Count(text)
	require.NotEqual(t, o200k, cl100k)

	assert.Equal(t, o200k, Count("gpt-5.6-sol", text))
	assert.Equal(t, o200k, Count("gpt-6-astra", text))
	assert.Equal(t, o200k, Count("gpt-4o-mini", text))
	assert.Equal(t, cl100k, Count("gpt-4", text))
	assert.Equal(t, cl100k, Count("gpt-3.5-turbo", text))
	assert.Equal(t, Estimate("claude-sonnet-5", text), Count("claude-sonnet-5", text))
}

func FuzzCountMatchesTiktoken(f *testing.F) {
	for _, text := range []string{
		"", "HelloHTTPServer's v2.3.4567", "I'm I'LL we've They'RE 'ſ",
		"中文ABC東京DEFghi かな한글🙂！\r\n// next", "ǅaʰ中ABⅥ²３٤e\u0301\u0308",
		"  \n  \r\n\t  indent\n\n\u00a0\u3000", "\x00\xff\xfe\xc3x", "<|endoftext|>",
		// 两段同为 16 字节，分别需要 2 和 11 个 token，交替后再重复第一段。
		"aaaaaaaaaaaaaaaa\nqzxqzxqzxqzxqzxq\naaaaaaaaaaaaaaaa\naaaaaaaaaaaaaaaa",
	} {
		f.Add(text)
	}
	cl, o := codec.NewCl100kBase(), codec.NewO200kBase()
	f.Fuzz(func(t *testing.T, text string) {
		// 超长连续片段按 Count 自身的分块约定计数，另有边界测试。
		if len(text) > maxRunBytes {
			t.Skip()
		}
		for _, tc := range []struct {
			model string
			codec *codec.Codec
		}{{"gpt-4", cl}, {"gpt-4o-mini", o}} {
			want, err := tc.codec.Count(text)
			require.NoError(t, err)
			assert.Equal(t, want, Count(tc.model, text), "%s: %q", tc.model, text)
		}
	})
}

func BenchmarkCount(b *testing.B) {
	// 单份代码短于缓存门槛，四份拼接模拟命中历史前缀后仍需分词的对话。
	code := strings.Repeat("func LookupWidget(ctx context.Context, id int64) (*Item, error) {\n\treturn store.Find(ctx, id) // 读取已保存的记录，返回错误信息\n}\n", 360)
	require.Less(b, len(code), countBlockBytes)
	for _, tc := range []struct{ name, model, text string }{
		{"short", "gpt-4o-mini", "Explain this code. 解释这段代码。"},
		{"o200k", "gpt-4o-mini", code},
		{"cl100k", "gpt-4", code},
		{"cached-history", "gpt-4o-mini", strings.Repeat(code, 4)},
		{"long-run", "gpt-4o-mini", strings.Repeat("没有标点的连续中文段落", 1024)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			require.Positive(b, Count(tc.model, tc.text)) // 单独预热词表，避免把初始化计入单次请求。
			b.SetBytes(int64(len(tc.text)))
			b.ReportAllocs()
			for b.Loop() {
				Count(tc.model, tc.text)
			}
		})
	}
}

// Long runs without separators are cut before encoding so BPE stays linear;
// ordinary text is counted exactly and cut runs stay within 0.5%.
func TestCountCutsOnlyLongRuns(t *testing.T) {
	encoder := codec.NewO200kBase()
	ordinary := strings.Repeat("func main() {\n\tfmt.Println(\"统计 token，按模型计费。\", 42)\n}\n| a | b |\n|---|---|\n", 200)
	want, _ := encoder.Count(ordinary)
	assert.Equal(t, want, Count("gpt-5.6-sol", ordinary))

	// 第 1024 字节的空格与后面的单词分段，但与全角空格属于同一连续段。
	prefix := strings.Repeat("abc ", 256)
	word := prefix + strings.Repeat("Widget", 175)
	spaces := prefix + strings.Repeat("\u3000", 342) + "word"
	assert.Equal(t, 434, Count("gpt-4", word))
	assert.Equal(t, 433, Count("gpt-4o-mini", word))
	assert.Equal(t, 430, Count("gpt-4", spaces))
	assert.Equal(t, 281, Count("gpt-4o-mini", spaces))

	rng := rand.New(rand.NewSource(1))
	var cjk strings.Builder
	for range 5000 {
		cjk.WriteRune(rune(0x4E00 + rng.Intn(0x9FA5-0x4E00)))
	}
	for _, text := range []string{cjk.String(), strings.Repeat("token", 2000), "a" + strings.Repeat(" ", 10000) + "b", strings.Repeat("=", 10000)} {
		exact, _ := encoder.Count(text)
		assert.InEpsilon(t, exact, Count("gpt-5.6-sol", text), 0.005)
	}
}

func TestCountLargeConversation(t *testing.T) {
	text := strings.Repeat("Alice's HTTP input 12345\n中文测试，hello world!  path/to/a. \n", 3200)
	for _, tc := range []struct {
		model   string
		encoder *codec.Codec
	}{{"gpt-4", codec.NewCl100kBase()}, {"gpt-4o-mini", codec.NewO200kBase()}} {
		for _, input := range []string{text, text + "next turn"} {
			want, err := tc.encoder.Count(input)
			require.NoError(t, err)
			assert.Equal(t, want, Count(tc.model, input))
		}
	}
}
