//go:build !tokenkit_rust

package tokenkit

import (
	"sync"

	"github.com/tiktoken-go/tokenizer/codec"
)

var (
	o200kBase  = sync.OnceValue(codec.NewO200kBase)
	cl100kBase = sync.OnceValue(codec.NewCl100kBase)
)

func countEncoded(cl100k bool, text string) (int, error) {
	if cl100k {
		return cl100kBase().Count(text)
	}
	return o200kBase().Count(text)
}

func estimateText(text string, w *weights) float64 {
	return estimateGo(text, w)
}
