//go:build tokenkit_rust && cgo

package tokenkit

//go:generate go run rust/generate.go
//go:generate rustc --edition=2021 --crate-type=staticlib -O rust/tokenizer.rs -o rust/build/libtokenkit.a

/*
#cgo LDFLAGS: -L${SRCDIR}/rust/build -ltokenkit
#cgo windows LDFLAGS: -lkernel32 -lntdll -luserenv -lws2_32 -ldbghelp -lsynchronization
#cgo linux LDFLAGS: -lgcc_s -lutil -lrt -lpthread -lm -ldl
#cgo noescape tokenkit_count
#cgo nocallback tokenkit_count
#cgo noescape tokenkit_estimate
#cgo nocallback tokenkit_estimate
#include <stdint.h>
#include <stdbool.h>
intptr_t tokenkit_count(const uint8_t *text, size_t len, bool cl100k);
double tokenkit_estimate(const uint8_t *text, size_t len, const double *weights, size_t weight_count);
*/
import "C"

import (
	"unicode/utf8"
	"unsafe"
)

func countEncoded(cl100k bool, text string) (int, error) {
	// regexp2 按 Go rune 遍历，每个非法字节各自替换成 U+FFFD。
	if !utf8.ValidString(text) {
		text = string([]rune(text))
	}
	// Rust 只在这次同步调用内借用正文，不持有 Go 指针。
	n := C.tokenkit_count((*C.uint8_t)(unsafe.Pointer(unsafe.StringData(text))), C.size_t(len(text)), C.bool(cl100k))
	if n < 0 {
		panic("tokenkit: Rust tokenizer failed")
	}
	return int(n), nil
}

func estimateText(text string, w *weights) float64 {
	// 短文本直接查 Go 表更省调用开销。非法 UTF-8 也交给 Go 逐字节处理，避免复制正文。
	const minRustEstimateBytes = 512
	if len(text) < minRustEstimateBytes || !utf8.ValidString(text) {
		return estimateGo(text, w)
	}
	data := (*C.uint8_t)(unsafe.Pointer(unsafe.StringData(text)))
	n := C.tokenkit_estimate(data, C.size_t(len(text)), (*C.double)(unsafe.Pointer(&w[0])), C.size_t(len(w)))
	if n < 0 {
		panic("tokenkit: Rust token estimate failed")
	}
	return float64(n)
}
