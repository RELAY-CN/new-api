package tokenkit

import (
	"crypto/sha256"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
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

func countCachedBlock(cl100k bool, text string) int {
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
	n, err := countEncoded(cl100k, text)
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

	total := 0
	for len(text) > 0 {
		end, cacheable := nextCountBlock(text)
		if cacheable {
			total += countCachedBlock(cl100k, text[:end])
		} else {
			n, _ := countEncoded(cl100k, text[:end])
			total += n
		}
		text = text[end:]
	}
	return total
}

func nextCountBlock(text string) (end int, cacheable bool) {
	// 空格与非空白之间一定会重置连续段。每个窗口只需找到一处这样的边界，
	// 就能跳过之前的逐字符分类，直到接近缓存分块点。
	start := 0
	for start+maxRunBytes < countBlockBytes {
		if len(text)-start <= maxRunBytes {
			return len(text), false
		}
		space := strings.LastIndexByte(text[start:start+maxRunBytes], ' ')
		if space < 0 {
			break
		}
		next := start + space + 1
		r, _ := utf8.DecodeRuneInString(text[next:])
		if unicode.IsSpace(r) {
			break
		}
		start = next
	}

	runClass, runStart := runNone, 0
	for offset, r := range text[start:] {
		i := start + offset
		class := runClassOf(r)
		// 两种编码都把单空格和后面的英文单词合成一段，切在空格前不会拆开一个 token。
		if i >= countBlockBytes && r == ' ' && runClass != runSpace && i+1 < len(text) && text[i+1] < utf8.RuneSelf && runClassOf(rune(text[i+1])) == runLetter {
			return i, true
		}
		if class != runClass {
			runClass, runStart = class, i
			continue
		}
		if class != runNumber && i-runStart >= maxRunBytes {
			return i, false
		}
	}
	return len(text), len(text) >= countBlockBytes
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
