package guards

import "testing"

func TestTokenOverlapRatio_EmptyInputs(t *testing.T) {
	if tokenOverlapRatio("", "hello") != 0 {
		t.Error("empty a should return 0")
	}
	if tokenOverlapRatio("hello", "") != 0 {
		t.Error("empty b should return 0")
	}
}
