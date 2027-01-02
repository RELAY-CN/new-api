//go:build ignore

// 从当前 Go 模块和工具链导出只读表，避免引入第二份词表或不同版本的 Unicode 数据。
package main

import (
	"encoding/binary"
	"hash/fnv"
	"log"
	"math/bits"
	"os"
	"unicode"

	"github.com/QuantumNous/new-api/tokenkit/internal/feature"
	"github.com/tiktoken-go/tokenizer/codec"
)

func main() {
	if err := os.MkdirAll("rust/build", 0755); err != nil {
		log.Fatal(err)
	}
	// v0.8.1 两套普通词表的连续 rank 数量，不含特殊标记。
	writeVocab(codec.NewCl100kBase(), 100_256)
	writeVocab(codec.NewO200kBase(), 199_998)

	classes := make([]byte, unicode.MaxRune+1)
	features := make([]byte, len(classes))
	for i := range classes {
		r := rune(i)
		features[i] = feature.Classify(r)
		// 高位记录是否按连续段估算，Rust 无需再维护特征编号和分类优先级。
		if feature.IsRun(features[i]) {
			features[i] |= 0x80
		}
		switch {
		case unicode.IsUpper(r) || unicode.IsTitle(r):
			classes[i] = 'U'
		case unicode.IsLower(r):
			classes[i] = 'L'
		case unicode.IsLetter(r):
			classes[i] = 'A'
		case unicode.IsMark(r):
			classes[i] = 'M'
		case unicode.IsNumber(r):
			classes[i] = 'N'
		case unicode.IsSpace(r):
			classes[i] = ' '
		}
	}
	if err := os.WriteFile("rust/build/classes.bin", classes, 0644); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("rust/build/features.bin", features, 0644); err != nil {
		log.Fatal(err)
	}
}

func writeVocab(enc *codec.Codec, size int) {
	// BPE 首轮只查双字节组合。用两个字节直接索引，零值表示未收录。
	pairs := make([]byte, (1<<16)*4)
	// 其余词条使用掩码和线性探测的偏移表，哈希碰撞时逐字节比较。
	mask := uint32(1<<bits.Len(uint(size)*2) - 1)
	data := make([]byte, 4+4*(mask+1))
	binary.LittleEndian.PutUint32(data, mask)
	for rank := range size {
		word, err := enc.Decode([]uint{uint(rank)})
		if err != nil || len(word) == 0 || len(word) > 255 {
			log.Fatalf("%s: invalid token at rank %d: %v", enc.GetName(), rank, err)
		}
		if len(word) == 2 {
			index := int(binary.LittleEndian.Uint16([]byte(word)))
			binary.LittleEndian.PutUint32(pairs[4*index:], uint32(rank+1))
			continue
		}
		h := fnv.New32a()
		h.Write([]byte(word))
		index := h.Sum32() & mask
		for binary.LittleEndian.Uint32(data[4+4*index:]) != 0 {
			index = (index + 1) & mask
		}
		binary.LittleEndian.PutUint32(data[4+4*index:], uint32(len(data)))
		data = binary.LittleEndian.AppendUint32(data, uint32(rank))
		data = append(data, byte(len(word)))
		data = append(data, word...)
	}
	if _, err := enc.Decode([]uint{uint(size)}); err == nil {
		log.Fatalf("%s: unexpected vocabulary size", enc.GetName())
	}
	if err := os.WriteFile("rust/build/"+enc.GetName()+".bin", append(data, pairs...), 0644); err != nil {
		log.Fatal(err)
	}
}
