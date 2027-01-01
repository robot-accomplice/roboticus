package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/core"
)

// ScriptPlugin implements Plugin by executing external scripts.
type ScriptPlugin struct {
	manifest Manifest
	dir      string
	scripts  map[string]string // tool name → script path
	timeout  time.Duration
	env      map[string]string
	runner   core.ProcessRunner // nil defaults to OSProcessRunner
	policy   PermissionPolicy
}

// NewScriptPlugin creates a script-based plugin with default OS process runner.
func NewScriptPlugin(manifest Manifest, dir string) *ScriptPlugin {
	return NewScriptPluginWithRunner(manifest, dir, nil)
}

// DefaultScriptTimeout bounds a plugin script that declares no timeout of its own. The operator
// ceiling (PermissionPolicy.MaxTimeoutSeconds) still applies on top.
const DefaultScriptTimeout = 30 * time.Second

// NewScriptPluginWithRunner creates a plugin with an injected process runner.
func NewScriptPluginWithRunner(manifest Manifest, dir string, runner core.ProcessRunner) *ScriptPlugin {
	timeout := DefaultScriptTimeout
	if manifest.TimeoutSeconds > 0 {
		timeout = time.Duration(manifest.TimeoutSeconds) * time.Second
	}
	sp := &ScriptPlugin{
		manifest: manifest,
		dir:      dir,
		scripts:  make(map[string]string),
		timeout:  timeout,
		env:      make(map[string]string),
		runner:   runner,
	}
	sp.discoverScripts()
	return sp
}

func (sp *ScriptPlugin) Name() string    { return sp.manifest.Name }
func (sp *ScriptPlugin) Version() string { return sp.manifest.Version }

func (sp *ScriptPlugin) Tools() []ToolDef {
	var tools []ToolDef
	for _, mt := range sp.manifest.Tools {
		td := ToolDef{
			Name:        mt.Name,
			Description: mt.Description,
			Permissions: mt.Permissions,
			PairedSkill: mt.PairedSkill,
		}
		// An explicit risk_level reaches caution, which the boolean cannot express.
		switch {
		case mt.RiskLevel != "":
			td.RiskLevel = mt.RiskLevel
		case mt.Dangerous:
			td.RiskLevel = RiskLevelHigh
		default:
			td.RiskLevel = RiskLevelSafe
		}
		// dangerous = true is a floor, not a default. Without this, a manifest that
		// sets both dangerous = true and risk_level = "safe" states two contradictory
		// things and the lower one wins.
		if mt.Dangerous && td.RiskLevel != RiskLevelHigh {
			td.RiskLevel = RiskLevelHigh
		}
		if mt.ParametersSchema != "" {
			td.Parameters = json.RawMessage(mt.ParametersSchema)
		} else {
			td.Parameters = defaultParameterSchema()
		}
		tools = append(tools, td)
	}
	return tools
}

func (sp *ScriptPlugin) Init() error {
	// Check requirements.
	for _, req := range sp.manifest.Requirements {
		if req.Command == "" {
			continue
		}
		_, err := exec.LookPath(req.Command)
		if err != nil && !req.Optional {
			return fmt.Errorf("missing requirement %s: %s", req.Name, req.InstallHint)
		}
	}
	return nil
}

func (sp *ScriptPlugin) ExecuteTool(ctx context.Context, toolName string, input json.RawMessage) (*ToolResult, error) {
	scriptPath, ok := sp.scripts[toolName]
	if !ok {
		return nil, fmt.Errorf("script plugin %s: tool %q not found", sp.manifest.Name, toolName)
	}

	baseEnv := make(map[string]string, len(sp.env)+1)
	baseEnv["ROBOTICUS_INPUT"] = string(input)
	for k, v := range sp.env {
		baseEnv[k] = v
	}

	result, err := core.ExecuteScript(ctx, scriptPath, nil, sp.timeout, core.ScriptExecConfig{
		RootDir:             sp.dir,
		AllowAbsolutePath:   true,
		AllowedInterpreters: sp.policy.AllowedInterpreters,
		MaxOutputBytes:      sp.policy.MaxOutputBytes,
		SandboxEnv:          sp.policy.SandboxEnv,
		BaseEnv:             baseEnv,
		Sandbox:             sp.policy.Sandbox,
		Confine:             sp.policy.ConfineScripts,
		WritableRoots:       sp.policy.ScriptWritableRoots,
		EnvPassthrough:      sp.policy.EnvPassthrough,
		ProtectedPaths:      sp.policy.ProtectedPaths,
		Runner:              sp.runner,
	})
	if err != nil {
		return &ToolResult{
			Success: false,
			Output:  fmt.Sprintf("error: %v", err),
		}, nil
	}
	if result.ExitCode != 0 {
		return &ToolResult{
			Success: false,
			Output:  fmt.Sprintf("exit status %d\nstderr: %s", result.ExitCode, result.Stderr),
		}, nil
	}

	return &ToolResult{
		Success: true,
		Output:  result.Stdout,
	}, nil
}

func (sp *ScriptPlugin) Shutdown() error { return nil }

// WithTimeout sets a custom execution timeout.
func (sp *ScriptPlugin) WithTimeout(timeout time.Duration) *ScriptPlugin {
	sp.timeout = timeout
	return sp
}

// WithEnv adds environment variables for script execution.
func (sp *ScriptPlugin) WithEnv(env map[string]string) *ScriptPlugin {
	for k, v := range env {
		sp.env[k] = v
	}
	return sp
}

// WithPolicy applies the shared execution policy used by registry-owned plugins.
//
// It CLAMPS the plugin's timeout to the operator's ceiling. The timeout came from the PLUGIN'S
// OWN manifest, so a plugin declaring timeout_seconds = 86400 held a script process for a day
// and the operator's skills.script_timeout_seconds could not bound it — the knob had no reader
// at all. A plugin may still ask for LESS than the ceiling; it may no longer ask for more.
func (sp *ScriptPlugin) WithPolicy(policy PermissionPolicy) *ScriptPlugin {
	sp.policy = policy
	if policy.MaxTimeoutSeconds > 0 {
		if ceiling := time.Duration(policy.MaxTimeoutSeconds) * time.Second; sp.timeout > ceiling {
			sp.timeout = ceiling
		}
	}
	return sp
}

var scriptExtensions = []string{".sh", ".py", ".rb", ".js", ".go", ""}

func (sp *ScriptPlugin) discoverScripts() {
	for _, tool := range sp.manifest.Tools {
		if path := findScript(sp.dir, tool.Name); path != "" {
			sp.scripts[tool.Name] = path
		}
	}
}

func findScript(dir, toolName string) string {
	if toolName == "" || toolName == "." || toolName == ".." || strings.Contains(toolName, "..") || strings.ContainsAny(toolName, `/\`) {
		return ""
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	for _, ext := range scriptExtensions {
		path, err := filepath.Abs(filepath.Join(absDir, toolName+ext))
		if err != nil || !strings.HasPrefix(path, absDir+string(filepath.Separator)) {
			continue
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

func defaultParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"prompt": {"type": "string", "description": "Primary task"},
			"working_dir": {"type": "string", "description": "Working directory"},
			"task": {"type": "string", "description": "Alternate instruction field"}
		},
		"required": ["prompt"]
	}`)
}

// Hash returns the SHA-256 of the plugin directory for change detection.
func (sp *ScriptPlugin) Hash() (string, error) {
	return DirHash(sp.dir)
}

// --- Script validation ---

// ValidateManifest checks a manifest for common errors.
func ValidateManifest(m *Manifest) error {
	if !ValidName(m.Name) {
		return fmt.Errorf("invalid plugin name: %q", m.Name)
	}
	if m.Version == "" {
		return fmt.Errorf("plugin %s: missing version", m.Name)
	}
	if strings.Contains(m.Name, "..") || strings.Contains(m.Name, "/") {
		return fmt.Errorf("plugin name contains path traversal: %q", m.Name)
	}
	for _, tool := range m.Tools {
		if tool.Name == "" || !validPluginName.MatchString(tool.Name) {
			return fmt.Errorf("plugin %s: invalid tool name: %q", m.Name, tool.Name)
		}
		// A typo must fail here. Left unchecked it would reach pluginRisk, which maps
		// any unknown level to safe.
		if tool.RiskLevel != "" && !ValidRiskLevels[tool.RiskLevel] {
			return fmt.Errorf("plugin %s: tool %q has invalid risk_level %q (must be safe, caution, or high)", m.Name, tool.Name, tool.RiskLevel)
		}
	}
	return nil
}
