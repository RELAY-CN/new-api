package tokenkit

import (
	"crypto/sha256"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/tiktoken-go/tokenizer"
	"github.com/tiktoken-go/tokenizer/codec"
)

var (
	o200kBase  = sync.OnceValue(func() tokenizer.Codec { return codec.NewO200kBase() })
	cl100kBase = sync.OnceValue(func() tokenizer.Codec { return codec.NewCl100kBase() })
)

// maxRunBytes bounds a run of letters, whitespace, or symbols passed to the
// encoder in one piece. BPE cost grows with the square of a pre-tokenized
// piece: 100,000 Chinese characters without punctuation take about 20 s in one
// piece. Cutting longer runs keeps counting linear; ordinary text has no such
// runs, and a cut changes the count only inside the run (under 0.5% for CJK).
const maxRunBytes = 1024

// 长会话重复提交历史前缀，只缓存分块摘要和计数，不保存用户正文。
const countBlockBytes = 64 << 10

type blockCount struct {
	hash   [sha256.Size]byte
	cl100k bool
	count  int
}

var blockCounts [8192]atomic.Pointer[blockCount]

func countBlock(encoder tokenizer.Codec, cl100k bool, text string) int {
	if len(text) < countBlockBytes {
		n, _ := encoder.Count(text)
		return n
	}
	// 避免把整段 string 复制成同样大小的临时 []byte。
	h := sha256.New()
	var buf [4096]byte
	for remaining := text; len(remaining) > 0; {
		n := copy(buf[:], remaining)
		h.Write(buf[:n])
		remaining = remaining[n:]
	}
	var key [sha256.Size]byte
	h.Sum(key[:0])
	slot := &blockCounts[(int(key[0])<<8|int(key[1]))%len(blockCounts)]
	if cached := slot.Load(); cached != nil && cached.hash == key && cached.cl100k == cl100k {
		return cached.count
	}
	n, err := encoder.Count(text)
	if err == nil {
		slot.Store(&blockCount{key, cl100k, n})
	}
	return n
}

// Count returns the token count of text for model. GPT and o-series models
// are counted with their tiktoken encoding; other models use Estimate.
func Count(model, text string) int {
	if text == "" {
		return 0
	}
	model = strings.ToLower(model)
	if ModelFamily(model) != FamilyOpenAI {
		return Estimate(model, text)
	}
	cl100k := usesCl100k(model)
	var encoder tokenizer.Codec
	if cl100k {
		encoder = cl100kBase()
	} else {
		encoder = o200kBase()
	}

	total, start := 0, 0
	runClass, runStart := runNone, 0
	for i, r := range text {
		class := runClassOf(r)
		// 两种编码都把单空格和后面的英文单词合成一段，切在空格前不会拆开一个 token。
		if i-start >= countBlockBytes && r == ' ' && runClass != runSpace && i+1 < len(text) && runClassOf(rune(text[i+1])) == runLetter && text[i+1] < utf8.RuneSelf {
			total += countBlock(encoder, cl100k, text[start:i])
			start = i
		}
		if class != runClass {
			runClass, runStart = class, i
			continue
		}
		if class != runNumber && i-runStart >= maxRunBytes {
			n, _ := encoder.Count(text[start:i])
			total += n
			start, runStart = i, i
		}
	}
	return total + countBlock(encoder, cl100k, text[start:])
}

type runClass int

const (
	runNone runClass = iota
	runLetter
	runNumber
	runSpace
	runSymbol
)

// runClassOf groups runes the way tiktoken's pre-tokenizer joins them into
// pieces. Digits are split into groups of three by the encoder itself.
func runClassOf(r rune) runClass {
	if r < utf8.RuneSelf {
		switch {
		case 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z':
			return runLetter
		case '0' <= r && r <= '9':
			return runNumber
		case r == ' ' || '\t' <= r && r <= '\r':
			return runSpace
		default:
			return runSymbol
		}
	}
	switch {
	case unicode.IsLetter(r) || unicode.IsMark(r):
		return runLetter
	case unicode.IsNumber(r):
		return runNumber
	case unicode.IsSpace(r):
		return runSpace
	default:
		return runSymbol
	}
}

// usesCl100k reports whether an OpenAI model predates o200k_base: GPT-4 (but
// not GPT-4o, GPT-4.1, or GPT-4.5) and GPT-3.5. Every later model, including
// GPT-5, GPT-6, and the o-series, uses o200k_base.
func usesCl100k(model string) bool {
	model = strings.TrimPrefix(model, "ft:")
	return model == "gpt-4" || strings.HasPrefix(model, "gpt-4-") ||
		strings.HasPrefix(model, "gpt-3.5") || strings.HasPrefix(model, "gpt-35")
}
