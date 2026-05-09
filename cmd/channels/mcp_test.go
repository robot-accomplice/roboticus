package channels

import (
	"strings"
	"testing"
)

func TestMCPWriteControls_NonRESTControlUnavailable(t *testing.T) {
	tests := []struct {
		name string
		run  func() error
	}{
		{name: "connect", run: func() error { return mcpConnectCmd.RunE(mcpConnectCmd, []string{"filesystem"}) }},
		{name: "disconnect", run: func() error { return mcpDisconnectCmd.RunE(mcpDisconnectCmd, []string{"filesystem"}) }},
		{name: "test", run: func() error { return mcpTestCmd.RunE(mcpTestCmd, []string{"filesystem"}) }},
		{name: "validate-sse", run: func() error { return mcpValidateSSECmd.RunE(mcpValidateSSECmd, []string{"filesystem"}) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.run()
			if err == nil || !strings.Contains(err.Error(), "non-REST") {
				t.Fatalf("%s error = %v, want non-REST unavailable", tt.name, err)
			}
		})
	}
}
