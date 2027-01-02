// Package feature 供 Go 估算器和 Rust 构建时的分类表生成器共用字符规则。
package feature

import "unicode"

// 各特征对应模型权重数组中的一个位置。
const (
	Word byte = iota
	Number
	CJK
	Symbol
	MathSymbol
	URLDelim
	AtSign
	Emoji
	Newline // 换行或制表符
	Space   // 其余空白字符
	Count
)

// IsRun 表示同类连续字符是否只计算一次。
func IsRun(kind byte) bool {
	return kind == Word || kind == Number
}

// Classify 按校准时的优先级归类。汉字、假名和韩文逐字计数，数学字母和数字按连续段计数。
func Classify(r rune) byte {
	switch {
	case r == '\n' || r == '\t':
		return Newline
	case unicode.IsSpace(r):
		return Space
	case unicode.Is(unicode.Han, r) || (r >= 0x3040 && r <= 0x30FF) || (r >= 0xAC00 && r <= 0xD7A3):
		return CJK
	case (r >= 0x1F300 && r <= 0x1F9FF) || (r >= 0x2600 && r <= 0x27BF) || (r >= 0x1FA00 && r <= 0x1FAFF):
		return Emoji
	case unicode.IsLetter(r):
		return Word
	case unicode.IsNumber(r):
		return Number
	case isMathSymbol(r):
		return MathSymbol
	}
	switch r {
	case '@':
		return AtSign
	case '/', ':', '?', '&', '=', ';', '#', '%':
		return URLDelim
	}
	return Symbol
}

func isMathSymbol(r rune) bool {
	switch r {
	case '±', '×', '÷', '¬', '°', '′', '″', '‴', '¹', '²', '³', '⁰':
		return true
	}
	// 上下标从 ⁴ 到 ₎ 连续，⁰ 和 ¹²³ 分散在其他码位。
	return (r >= 0x2074 && r <= 0x208E) ||
		(r >= 0x2200 && r <= 0x22FF) || // mathematical operators
		(r >= 0x2A00 && r <= 0x2AFF) || // supplemental mathematical operators
		(r >= 0x1D400 && r <= 0x1D7FF) // mathematical alphanumeric symbols
}
