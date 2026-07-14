package llm

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strings"
)

// errUnsupportedGGUFType / errUnsupportedGGUFArrayElem stop the parse (Ok=false) on a value type the
// skipper does not model, so an unrecognized encoding degrades to "no fit" rather than a mis-skip.
var (
	errUnsupportedGGUFType      = errors.New("gguf: unsupported metadata value type")
	errUnsupportedGGUFArrayElem = errors.New("gguf: unsupported array element type")
)

// GGUFModelShape is the subset of a GGUF file's metadata needed to size a VRAM-fitting partial GPU
// offload: the transformer block (layer) count and the attention dimensions that drive the KV-cache
// footprint. All fields are read from the file itself (the authoritative source), so the fit works for
// any model, not only shipped-catalog entries. Ok is false when the file cannot be read/parsed or the
// block_count key is absent (the caller then declines to compute a fit and keeps the default offload).
type GGUFModelShape struct {
	BlockCount   int // <arch>.block_count: number of transformer layers
	EmbeddingLen int // <arch>.embedding_length: hidden size
	HeadCount    int // <arch>.attention.head_count: query heads
	HeadCountKV  int // <arch>.attention.head_count_kv: KV heads (GQA); == HeadCount for MHA
	Ok           bool
}

// gguf value-type tags (GGUF spec). Only the sizes matter here: we read the few uint32 keys we need
// and skip every other value by its wire size.
const (
	ggufTypeUint8   = 0
	ggufTypeInt8    = 1
	ggufTypeUint16  = 2
	ggufTypeInt16   = 3
	ggufTypeUint32  = 4
	ggufTypeInt32   = 5
	ggufTypeFloat32 = 6
	ggufTypeBool    = 7
	ggufTypeString  = 8
	ggufTypeArray   = 9
	ggufTypeUint64  = 10
	ggufTypeInt64   = 11
	ggufTypeFloat64 = 12
)

// ggufMagic is "GGUF" little-endian.
var ggufMagic = [4]byte{'G', 'G', 'U', 'F'}

// ReadGGUFModelShape parses just the metadata header of a GGUF file (never the tensor data) to extract
// the layer count and attention dims. It reads sequentially and skips values it does not need, so it
// touches only the leading metadata region. Returns Ok=false (not an error) on any parse failure so the
// caller degrades to the default offload rather than risking a bad fit.
func ReadGGUFModelShape(path string) GGUFModelShape {
	f, err := os.Open(path)
	if err != nil {
		return GGUFModelShape{}
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)

	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil || magic != ggufMagic {
		return GGUFModelShape{}
	}
	var version uint32
	if err := binary.Read(r, binary.LittleEndian, &version); err != nil || version < 2 {
		return GGUFModelShape{} // v1 used 32-bit counts; the bundled/catalog models are all v2/v3
	}
	var tensorCount, kvCount uint64
	if err := binary.Read(r, binary.LittleEndian, &tensorCount); err != nil {
		return GGUFModelShape{}
	}
	if err := binary.Read(r, binary.LittleEndian, &kvCount); err != nil {
		return GGUFModelShape{}
	}

	shape := GGUFModelShape{}
	for i := uint64(0); i < kvCount; i++ {
		key, err := readGGUFString(r)
		if err != nil {
			return GGUFModelShape{}
		}
		var vtype uint32
		if err := binary.Read(r, binary.LittleEndian, &vtype); err != nil {
			return GGUFModelShape{}
		}
		// Capture the uint32 keys we need by suffix (the arch prefix varies: qwen2/llama/...).
		if vtype == ggufTypeUint32 {
			var v uint32
			if err := binary.Read(r, binary.LittleEndian, &v); err != nil {
				return GGUFModelShape{}
			}
			switch {
			case strings.HasSuffix(key, ".block_count"):
				shape.BlockCount = int(v)
			case strings.HasSuffix(key, ".embedding_length"):
				shape.EmbeddingLen = int(v)
			case strings.HasSuffix(key, ".attention.head_count"):
				shape.HeadCount = int(v)
			case strings.HasSuffix(key, ".attention.head_count_kv"):
				shape.HeadCountKV = int(v)
			}
			continue
		}
		if err := skipGGUFValue(r, vtype); err != nil {
			return GGUFModelShape{}
		}
	}
	// block_count is the load-bearing field; without it there is no fit to compute.
	shape.Ok = shape.BlockCount > 0
	return shape
}

// readGGUFString reads a GGUF string (uint64 length prefix + raw bytes).
func readGGUFString(r io.Reader) (string, error) {
	var n uint64
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return "", err
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

// ggufScalarSize returns the wire size of a fixed-width GGUF scalar type, or -1 for variable/compound
// types (string, array) that skipGGUFValue handles specially.
func ggufScalarSize(vtype uint32) int64 {
	switch vtype {
	case ggufTypeUint8, ggufTypeInt8, ggufTypeBool:
		return 1
	case ggufTypeUint16, ggufTypeInt16:
		return 2
	case ggufTypeUint32, ggufTypeInt32, ggufTypeFloat32:
		return 4
	case ggufTypeUint64, ggufTypeInt64, ggufTypeFloat64:
		return 8
	default:
		return -1
	}
}

// skipGGUFValue advances past one metadata value of the given type without retaining it. Arrays and
// strings (e.g. the tokenizer vocab) can be large but are read sequentially from the buffered reader.
func skipGGUFValue(r *bufio.Reader, vtype uint32) error {
	if sz := ggufScalarSize(vtype); sz >= 0 {
		_, err := io.CopyN(io.Discard, r, sz)
		return err
	}
	switch vtype {
	case ggufTypeString:
		var n uint64
		if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
			return err
		}
		_, err := io.CopyN(io.Discard, r, int64(n))
		return err
	case ggufTypeArray:
		var elemType uint32
		if err := binary.Read(r, binary.LittleEndian, &elemType); err != nil {
			return err
		}
		var count uint64
		if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
			return err
		}
		if sz := ggufScalarSize(elemType); sz >= 0 {
			_, err := io.CopyN(io.Discard, r, sz*int64(count))
			return err
		}
		if elemType == ggufTypeString {
			for j := uint64(0); j < count; j++ {
				if _, err := readGGUFString(r); err != nil {
					return err
				}
			}
			return nil
		}
		return errUnsupportedGGUFArrayElem
	default:
		return errUnsupportedGGUFType
	}
}
