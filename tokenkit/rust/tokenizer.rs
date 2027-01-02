use std::cmp::Reverse;
use std::collections::BinaryHeap;
use std::{panic, slice, str};

fn class(c: char) -> u8 {
    include_bytes!("build/classes.bin")[c as usize]
}

fn span(text: &str, matches: impl Fn(char) -> bool) -> usize {
    text.find(|c| !matches(c)).unwrap_or(text.len())
}

fn contraction(text: &str) -> usize {
    if text.starts_with('\'') {
        for suffix in ["'s", "'t", "'re", "'ve", "'m", "'ll", "'d", "'ſ"] {
            if text
                .as_bytes()
                .get(..suffix.len())
                .is_some_and(|s| s.eq_ignore_ascii_case(suffix.as_bytes()))
            {
                return suffix.len();
            }
        }
    }
    0
}

fn word_len(text: &str, cl100k: bool) -> usize {
    if cl100k {
        return span(text, |c| matches!(class(c), b'U' | b'L' | b'A'));
    }

    // o200k 优先匹配大写段接小写段。Lo、Lm 和组合标记可归入任一段，
    // 末尾纯大写后缀要留给下一次匹配，除非整个单词都是大写。
    let mut end = 0;
    let mut lower_end = 0;
    let mut in_lower = false;
    for c in text.chars() {
        let kind = class(c);
        match kind {
            b'U' if !in_lower => (),
            b'L' => in_lower = true,
            b'A' | b'M' => (),
            _ => break,
        }
        end += c.len_utf8();
        if kind != b'U' {
            lower_end = end;
        }
    }
    if lower_end == 0 {
        end
    } else {
        lower_end
    }
}

// 按 tiktoken-go 的分支优先级返回首个片段的字节长度，不分配正则匹配对象。
fn piece_len(text: &str, cl100k: bool) -> usize {
    let first = text.chars().next().unwrap();
    let kind = class(first);
    if cl100k {
        let len = contraction(text);
        if len != 0 {
            return len;
        }
    }
    if kind == b'N' {
        return text
            .chars()
            .take(3)
            .take_while(|&c| class(c) == b'N')
            .map(char::len_utf8)
            .sum();
    }
    if !matches!(first, '\r' | '\n') {
        let prefix = match kind {
            b'U' | b'L' | b'A' => 0,
            b'M' if !cl100k => 0,
            _ => first.len_utf8(),
        };
        let len = word_len(&text[prefix..], cl100k);
        if len != 0 {
            let end = prefix + len;
            return if cl100k {
                end
            } else {
                end + contraction(&text[end..])
            };
        }
    }

    let space = usize::from(first == ' ');
    let symbols = span(&text[space..], |c| {
        c != '\x7f' && matches!(class(c), 0 | b'M')
    });
    if symbols != 0 {
        let end = space + symbols;
        return end
            + span(&text[end..], |c| {
                matches!(c, '\r' | '\n') || (!cl100k && c == '/')
            });
    }

    // 当前 regexp2 生成器回退到首个换行；无换行时给后面的词保留一个空白。
    let end = span(text, |c| class(c) == b' ' && !matches!(c, '\n' | '\r'));
    let line_break = span(&text[end..], |c| matches!(c, '\n' | '\r'));
    if line_break != 0 || end == text.len() || end == first.len_utf8() {
        return end + line_break;
    }
    text[..end].char_indices().next_back().unwrap().0
}

fn read_u32(data: &[u8]) -> u32 {
    u32::from_le_bytes(data[..4].try_into().unwrap())
}

// 生成词表时已验证词长不超过 255 字节。只存相邻长度，避免为每字节存两个指针宽的下标。
#[derive(Clone, Copy)]
struct Token {
    prev_len: u8,
    len: u8,
}

struct Encoder {
    vocab: &'static [u8],
    tokens: Vec<Token>,
    pairs: BinaryHeap<Reverse<(u32, usize, u8)>>,
}

impl Encoder {
    fn rank(&self, word: &[u8]) -> Option<u32> {
        if let &[lo, hi] = word {
            // 词表末尾按小端字节对存放 rank + 1，未收录的组合为零。
            const PAIR_TABLE_BYTES: usize = (1 << 16) * 4;
            let pairs = &self.vocab[self.vocab.len() - PAIR_TABLE_BYTES..];
            let index = u16::from_le_bytes([lo, hi]) as usize;
            return read_u32(&pairs[4 * index..]).checked_sub(1);
        }
        if word.len() > u8::MAX as usize {
            return None;
        }
        // 与 generate.go 的 FNV-1a 索引对应，词表随程序只读映射。
        let hash = word.iter().fold(2_166_136_261u32, |h, &b| {
            (h ^ b as u32).wrapping_mul(16_777_619)
        });
        let mask = read_u32(self.vocab);
        let mut index = hash & mask;
        loop {
            let offset = read_u32(&self.vocab[4 + 4 * index as usize..]) as usize;
            if offset == 0 {
                return None;
            }
            let entry = &self.vocab[offset..];
            if entry[4] as usize == word.len() && entry[5..].starts_with(word) {
                return Some(read_u32(entry));
            }
            index = (index + 1) & mask;
        }
    }

    fn queue_pair(&mut self, piece: &[u8], start: usize) {
        let right = start + self.tokens[start].len as usize;
        if right == piece.len() {
            return;
        }
        let end = right + self.tokens[right].len as usize;
        if let Some(rank) = self.rank(&piece[start..end]) {
            self.pairs.push(Reverse((rank, start, (end - start) as u8)));
        }
    }

    fn count_bpe(&mut self, piece: &[u8]) -> usize {
        let mut count = piece.len();
        self.tokens.clear();
        self.tokens.resize(
            count + 1,
            Token {
                prev_len: 1,
                len: 1,
            },
        );
        for i in 0..count - 1 {
            self.queue_pair(piece, i);
        }
        // rank 相同先合并最左侧。已被其他合并覆盖的旧候选直接丢弃。
        while let Some(Reverse((_, start, len))) = self.pairs.pop() {
            let right = start + self.tokens[start].len as usize;
            let end = start + len as usize;
            if right == start || right + self.tokens[right].len as usize != end {
                continue;
            }
            self.tokens[start].len = len;
            self.tokens[right].len = 0;
            self.tokens[end].prev_len = len;
            count -= 1;
            if start > 0 {
                self.queue_pair(piece, start - self.tokens[start].prev_len as usize);
            }
            self.queue_pair(piece, start);
        }
        count
    }
}

/// # Safety
/// 调用方保证非空输入在调用期间是只读、有效的 UTF-8 字节区间。
#[no_mangle]
pub unsafe extern "C" fn tokenkit_count(data: *const u8, len: usize, cl100k: bool) -> isize {
    if len == 0 {
        return 0;
    }
    // Rust 的异常不能越过 C ABI，出错时由 Go 中断本次请求，避免缓存错误计数。
    panic::catch_unwind(|| {
        let mut text = unsafe { str::from_utf8_unchecked(slice::from_raw_parts(data, len)) };
        let mut encoder = Encoder {
            vocab: if cl100k {
                include_bytes!("build/cl100k_base.bin")
            } else {
                include_bytes!("build/o200k_base.bin")
            },
            tokens: Vec::new(),
            pairs: BinaryHeap::new(),
        };
        let mut count = 0;
        // 只在本次调用中借用需做 BPE 的片段。长度仅用于选槽，复用前必须核对正文。
        let mut recent = [("", 0); 32];
        while !text.is_empty() {
            // tiktoken-go v0.8.1 的 ASCII 位图排除了 DEL。它分隔前后片段，自身不产出 token。
            if let Some(rest) = text.strip_prefix('\x7f') {
                text = rest;
                continue;
            }
            let (piece, rest) = text.split_at(piece_len(text, cl100k));
            text = rest;
            if piece.len() == 1 || encoder.rank(piece.as_bytes()).is_some() {
                count += 1;
                continue;
            }
            let slot = &mut recent[piece.len() % recent.len()];
            if slot.0 != piece {
                *slot = (piece, encoder.count_bpe(piece.as_bytes()));
            }
            count += slot.1;
        }
        count as isize
    })
    .unwrap_or(-1)
}

/// # Safety
/// 非空输入须为有效 UTF-8，权重数组包含 weight_count 个 f64，两者在调用期间只读。
#[no_mangle]
pub unsafe extern "C" fn tokenkit_estimate(
    data: *const u8,
    len: usize,
    weights: *const f64,
    weight_count: usize,
) -> f64 {
    if len == 0 {
        return 0.0;
    }
    panic::catch_unwind(|| {
        const RUN_FLAG: u8 = 0x80;
        let features = include_bytes!("build/features.bin");
        let text = unsafe { str::from_utf8_unchecked(slice::from_raw_parts(data, len)) };
        let weights = unsafe { slice::from_raw_parts(weights, weight_count) };
        let mut previous = u8::MAX;
        let mut count = 0.0;
        for c in text.chars() {
            let kind = features[c as usize];
            // 保持逐字符的浮点累加顺序，避免临界值在 Go 向上取整后少算或多算一个 token。
            if kind != previous || kind & RUN_FLAG == 0 {
                count += weights[(kind & !RUN_FLAG) as usize];
            }
            previous = kind;
        }
        count
    })
    .unwrap_or(-1.0)
}
