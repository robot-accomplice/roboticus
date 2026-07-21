package llm

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// ggufKV is one metadata key/value for the synthetic-file builder.
type ggufKV struct {
	key    string
	vtype  uint32
	scalar uint32   // for uint32 values
	str    string   // for string values
	strArr []string // for string-array values
}

func writeGGUFString(b *bytes.Buffer, s string) {
	_ = binary.Write(b, binary.LittleEndian, uint64(len(s)))
	b.WriteString(s)
}

// buildSyntheticGGUF assembles a minimal but spec-shaped GGUF header so the parser can be tested
// without a multi-GB real model file.
func buildSyntheticGGUF(t *testing.T, kvs []ggufKV) string {
	t.Helper()
	var b bytes.Buffer
	b.Write(ggufMagic[:])
	_ = binary.Write(&b, binary.LittleEndian, uint32(3))        // version
	_ = binary.Write(&b, binary.LittleEndian, uint64(0))        // tensor_count
	_ = binary.Write(&b, binary.LittleEndian, uint64(len(kvs))) // kv_count
	for _, kv := range kvs {
		writeGGUFString(&b, kv.key)
		_ = binary.Write(&b, binary.LittleEndian, kv.vtype)
		switch kv.vtype {
		case ggufTypeUint32:
			_ = binary.Write(&b, binary.LittleEndian, kv.scalar)
		case ggufTypeString:
			writeGGUFString(&b, kv.str)
		case ggufTypeArray:
			// string array (tokenizer-style)
			_ = binary.Write(&b, binary.LittleEndian, uint32(ggufTypeString))
			_ = binary.Write(&b, binary.LittleEndian, uint64(len(kv.strArr)))
			for _, s := range kv.strArr {
				writeGGUFString(&b, s)
			}
		default:
			t.Fatalf("test builder: unhandled vtype %d", kv.vtype)
		}
	}
	path := filepath.Join(t.TempDir(), "synthetic.gguf")
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadGGUFModelShape(t *testing.T) {
	// Order deliberately interleaves the target uint32 keys with a string and a (post-target) string
	// array, so the parser is proven to both capture-by-suffix and skip variable-length values.
	path := buildSyntheticGGUF(t, []ggufKV{
		{key: "general.name", vtype: ggufTypeString, str: "Qwen2.5 14B"},
		{key: "qwen2.block_count", vtype: ggufTypeUint32, scalar: 48},
		{key: "qwen2.embedding_length", vtype: ggufTypeUint32, scalar: 5120},
		{key: "qwen2.attention.head_count", vtype: ggufTypeUint32, scalar: 40},
		{key: "qwen2.attention.head_count_kv", vtype: ggufTypeUint32, scalar: 8},
		{key: "tokenizer.ggml.tokens", vtype: ggufTypeArray, strArr: []string{"a", "bb", "ccc"}},
	})
	got := ReadGGUFModelShape(path)
	if !got.Ok {
		t.Fatal("expected Ok=true for a well-formed GGUF with block_count")
	}
	if got.BlockCount != 48 || got.EmbeddingLen != 5120 || got.HeadCount != 40 || got.HeadCountKV != 8 {
		t.Errorf("wrong shape: %+v", got)
	}
}

func TestReadGGUFModelShape_Degrades(t *testing.T) {
	// Missing block_count -> Ok=false (caller keeps the default offload rather than guessing).
	path := buildSyntheticGGUF(t, []ggufKV{
		{key: "general.name", vtype: ggufTypeString, str: "no layers here"},
	})
	if got := ReadGGUFModelShape(path); got.Ok {
		t.Error("expected Ok=false when block_count is absent")
	}
	// Not a GGUF file at all -> Ok=false, no panic.
	bad := filepath.Join(t.TempDir(), "notgguf.bin")
	_ = os.WriteFile(bad, []byte("this is not a gguf file"), 0o644)
	if got := ReadGGUFModelShape(bad); got.Ok {
		t.Error("expected Ok=false for a non-GGUF file")
	}
	if got := ReadGGUFModelShape("/no/such/path.gguf"); got.Ok {
		t.Error("expected Ok=false for a missing file")
	}
}
