package daemon

import (
	"os"
	"os/user"
	"runtime"

	"github.com/kardianos/service"
)

// optionSystemdScriptKey is kardianos's Option key for a custom systemd unit
// template (kardianos service@v1.2.4 service.go: optionSystemdScript).
const optionSystemdScriptKey = "SystemdScript"

// roboticusSystemdScript overrides kardianos's default systemd unit template for
// ONE reason: a sane RestartSec. The default hardcodes RestartSec=120, which with
// Restart=always blanks the service for two full minutes on every restart — a
// clean graceful restart (config reload, manual restart) presents as a ~2-minute
// "website not responding" outage. Everything else mirrors the kardianos default
// verbatim (same template context + funcmap, so User=, EnvVars, Restart, the
// EnvironmentFile, etc. render identically); only RestartSec changes.
const roboticusSystemdScript = `[Unit]
Description={{.Description}}
ConditionFileIsExecutable={{.Path|cmdEscape}}
{{range $i, $dep := .Dependencies}}
{{$dep}} {{end}}

[Service]
StartLimitInterval=5
StartLimitBurst=10
ExecStart={{.Path|cmdEscape}}{{range .Arguments}} {{.|cmd}}{{end}}
{{if .ChRoot}}RootDirectory={{.ChRoot|cmd}}{{end}}
{{if .WorkingDirectory}}WorkingDirectory={{.WorkingDirectory|cmdEscape}}{{end}}
{{if .UserName}}User={{.UserName}}{{end}}
{{if .ReloadSignal}}ExecReload=/bin/kill -{{.ReloadSignal}} "$MAINPID"{{end}}
{{if .PIDFile}}PIDFile={{.PIDFile|cmd}}{{end}}
{{if and .LogOutput .HasOutputFileSupport -}}
StandardOutput=file:{{.LogDirectory}}/{{.Name}}.out
StandardError=file:{{.LogDirectory}}/{{.Name}}.err
{{- end}}
{{if gt .LimitNOFILE -1 }}LimitNOFILE={{.LimitNOFILE}}{{end}}
{{if .Restart}}Restart={{.Restart}}{{end}}
{{if .SuccessExitStatus}}SuccessExitStatus={{.SuccessExitStatus}}{{end}}
RestartSec=3
EnvironmentFile=-/etc/sysconfig/{{.Name}}

{{range $k, $v := .EnvVars -}}
Environment={{$k}}={{$v}}
{{end -}}

[Install]
WantedBy=multi-user.target
`

// installingUserHome resolves the REAL installing user and home directory for a
// system-service install. `roboticus service install` writes to
// /etc/systemd/system, so it runs under sudo — where os.Getenv("HOME") is /root
// and no User= is set, producing a root-owned, /root-homed service while --config
// points at the invoking user's ~/.roboticus (a split-brain / empty-data
// instance). sudo exports SUDO_USER (the original user); we resolve their home so
// the unit runs as them against their data dir. Falls back to the current HOME
// (the non-sudo / direct-user case, and Windows where SUDO_USER is absent).
func installingUserHome() (userName, home string) {
	if su := os.Getenv("SUDO_USER"); su != "" && su != "root" {
		if u, err := user.Lookup(su); err == nil {
			return su, u.HomeDir
		}
		return su, ""
	}
	return "", os.Getenv("HOME")
}

// applyServiceUserAndUnit sets the resolved User= and HOME onto the install
// config, and (on Linux) the RestartSec-corrected systemd template. macOS installs
// via a per-user launch agent (its own path) and never renders these; on Windows
// SUDO_USER is absent so UserName is left unset (service keeps its prior account).
func applyServiceUserAndUnit(cfg *service.Config, envVars map[string]string) {
	userName, home := installingUserHome()
	if home != "" {
		envVars["HOME"] = home
	}
	if userName != "" {
		cfg.UserName = userName
	}
	if runtime.GOOS == "linux" {
		if cfg.Option == nil {
			cfg.Option = service.KeyValue{}
		}
		cfg.Option[optionSystemdScriptKey] = roboticusSystemdScript
	}
}
