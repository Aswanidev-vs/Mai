package kittenasr

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// tokenizer is the HuggingFace byte-level BPE vocabulary: decoding, token
// lookup and encoding (needed to build the chat prompt exactly as the
// reference implementation tokenizes it).
type tokenizer struct {
	idToToken []string
	tokenToID map[string]int
	byteDec   map[rune]byte
	byteEnc   map[byte]rune
	ranks     map[string]int // "first\x00second" -> merge rank
	specials  []string       // added tokens, longest first
}

func loadTokenizer(dir string) (*tokenizer, error) {
	var vocab map[string]int
	if err := readJSON(filepath.Join(dir, "vocab.json"), &vocab); err != nil {
		return nil, err
	}
	// added_tokens.json holds the special tokens (<|im_start|>, <|audio_pad|>,
	// <asr_text>, ...); it is optional.
	var added map[string]int
	_ = readJSON(filepath.Join(dir, "added_tokens.json"), &added)
	for tok, id := range added {
		vocab[tok] = id
	}
	maxID := 0
	for _, id := range vocab {
		if id > maxID {
			maxID = id
		}
	}
	t := &tokenizer{
		idToToken: make([]string, maxID+1),
		tokenToID: vocab,
		byteDec:   byteDecoder(),
		ranks:     make(map[string]int),
	}
	t.byteEnc = make(map[byte]rune, len(t.byteDec))
	for r, b := range t.byteDec {
		t.byteEnc[b] = r
	}
	for tok, id := range vocab {
		t.idToToken[id] = tok
		if strings.HasPrefix(tok, "<") {
			t.specials = append(t.specials, tok)
		}
	}
	sort.Slice(t.specials, func(i, j int) bool { return len(t.specials[i]) > len(t.specials[j]) })
	if err := t.loadMerges(filepath.Join(dir, "merges.txt")); err != nil {
		return nil, err
	}
	return t, nil
}

// loadMerges reads merges.txt ("first second" per line, rank = line order).
func (t *tokenizer) loadMerges(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	rank := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		t.ranks[parts[0]+"\x00"+parts[1]] = rank
		rank++
	}
	return sc.Err()
}

// preTokenRE is the Qwen2/GPT-4 style pre-tokenizer split (without the
// lookahead alternative, which RE2 does not support; the trailing \s+
// alternative covers that case).
var preTokenRE = regexp.MustCompile(`(?i:'s|'t|'re|'ve|'m|'ll|'d)|[^\r\n\p{L}\p{N}]?\p{L}+|\p{N}{1,3}| ?[^\s\p{L}\p{N}]+[\r\n]*|\s*[\r\n]+|\s+`)

// encode tokenizes text: special tokens are atomic, the rest goes through
// byte-level BPE.
func (t *tokenizer) encode(text string) []int {
	var ids []int
	plain := 0
	for i := 0; i < len(text); {
		matched := ""
		for _, sp := range t.specials {
			if strings.HasPrefix(text[i:], sp) {
				matched = sp
				break
			}
		}
		if matched == "" {
			i++
			continue
		}
		ids = append(ids, t.encodePlain(text[plain:i])...)
		ids = append(ids, t.tokenToID[matched])
		i += len(matched)
		plain = i
	}
	ids = append(ids, t.encodePlain(text[plain:])...)
	return ids
}

func (t *tokenizer) encodePlain(text string) []int {
	var ids []int
	for _, chunk := range preTokenRE.FindAllString(text, -1) {
		for _, sym := range t.bpe(chunk) {
			if id, ok := t.tokenToID[sym]; ok {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// bpe applies the merge ranks to one pre-token's byte-level symbols.
func (t *tokenizer) bpe(chunk string) []string {
	syms := make([]string, len(chunk))
	for i := 0; i < len(chunk); i++ {
		syms[i] = string(t.byteEnc[chunk[i]])
	}
	for len(syms) > 1 {
		best, bestRank := -1, -1
		for i := 0; i+1 < len(syms); i++ {
			if r, ok := t.ranks[syms[i]+"\x00"+syms[i+1]]; ok && (bestRank < 0 || r < bestRank) {
				best, bestRank = i, r
			}
		}
		if best < 0 {
			break
		}
		merged := syms[best] + syms[best+1]
		syms = append(syms[:best], append([]string{merged}, syms[best+2:]...)...)
	}
	return syms
}

// id returns the vocabulary id of a token string, or -1.
func (t *tokenizer) id(tok string) int {
	if id, ok := t.tokenToID[tok]; ok {
		return id
	}
	return -1
}

// decode turns token ids into text by undoing the byte-level encoding.
func (t *tokenizer) decode(ids []int) string {
	buf := make([]byte, 0, len(ids)*4)
	for _, id := range ids {
		if id < 0 || id >= len(t.idToToken) {
			continue
		}
		for _, r := range t.idToToken[id] {
			if b, ok := t.byteDec[r]; ok {
				buf = append(buf, b)
			} else if r < utf8.RuneSelf {
				buf = append(buf, byte(r))
			}
		}
	}
	return string(buf)
}

// byteDecoder is the inverse of GPT-2's bytes_to_unicode map.
func byteDecoder() map[rune]byte {
	out := make(map[rune]byte, 256)
	extra := 0
	for b := 0; b < 256; b++ {
		r := rune(b)
		printable := (b >= '!' && b <= '~') || (b >= 0xA1 && b <= 0xAC) || (b >= 0xAE && b <= 0xFF)
		if !printable {
			r = rune(256 + extra)
			extra++
		}
		out[r] = byte(b)
	}
	return out
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
