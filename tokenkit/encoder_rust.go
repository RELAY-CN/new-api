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
#include <stdint.h>
#include <stdbool.h>
intptr_t tokenkit_count(const uint8_t *text, size_t len, bool cl100k);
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
