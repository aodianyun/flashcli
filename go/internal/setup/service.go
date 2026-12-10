package setup

import (
	"path"
	"strings"
)

// systemdUnitDir is a variable so Linux tests can point unit writes at a
// temporary directory instead of the host's /etc/systemd/system.
var systemdUnitDir = "/etc/systemd/system"

func systemdUnit(opts Options, binDir string) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=flashserver model scheduler\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n")
	// Restart=always, not on-failure: systemd treats a SIGTERM/SIGINT exit as
	// clean, so an unrequested termination would never be recovered by
	// Restart=on-failure (a stop job is never restarted either, so an explicit
	// `systemctl stop` still stays stopped). The start limit stops a crash loop
	// from restarting forever.
	b.WriteString("StartLimitIntervalSec=300\n")
	b.WriteString("StartLimitBurst=10\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	if opts.User != "" && opts.User != "root" {
		b.WriteString("User=" + opts.User + "\n")
	}
	b.WriteString("Environment=FLASHCLI_HOME=" + opts.Home + "\n")
	if opts.DeviceID != "" {
		b.WriteString("Environment=FLASHCLI_DEVICE_ID=" + opts.DeviceID + "\n")
	}
	writeSystemdEnv(&b, "FLASHCLI_HARDWARE_VENDOR", opts.HardwareVendor)
	writeSystemdEnv(&b, "FLASHCLI_HARDWARE_MODEL", opts.HardwareModel)
	writeSystemdEnv(&b, "FLASHCLI_HARDWARE_SERIAL", opts.HardwareSerial)
	pathEnv := opts.PathEnv
	if pathEnv == "" {
		// Keep the WSL driver mount visible to nvidia-smi even when the unit is
		// started by a minimal systemd environment. The path is harmless on
		// bare-metal Linux where it does not exist.
		pathEnv = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/usr/lib/wsl/lib"
	}
	b.WriteString("Environment=PATH=" + pathEnv + "\n")
	if opts.Home != "" {
		b.WriteString("Environment=HOME=" + path.Dir(opts.Home) + "\n")
	}
	b.WriteString("ExecStart=" + path.Join(binDir, "flashserver") + " --config " + opts.ConfigPath + "\n")
	b.WriteString("Restart=always\n")
	b.WriteString("RestartSec=3\n")
	// The daemon exits with 128+signal for a handled termination signal (130 for
	// SIGINT, 143 for SIGTERM) so the status is recorded. Declaring them keeps a
	// requested stop a success; SIGKILL and crash signals are still failures.
	b.WriteString("SuccessExitStatus=130 143\n")
	b.WriteString("LimitNOFILE=1048576\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	return b.String()
}

// writeSystemdEnv writes one quoted Environment= line. DMI values commonly
// contain spaces, so they must be quoted; %% keeps a literal percent sign.
func writeSystemdEnv(b *strings.Builder, key, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	value = strings.ReplaceAll(value, "%", "%%")
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	b.WriteString("Environment=" + key + `="` + value + "\"\n")
}

// agentSystemdUnit is the local control plane unit. The agent runs as root so
// it can control the flashserver unit through systemd; the loopback API is
// protected by the token written to AgentControlFile.
// agentHealthURL is the API URL the agent probes. It is derived from the final
// listen address at unit-write time, so an install-time port switch (8790 ->
// 18790) is reflected instead of leaving the agent on the old port.
func agentHealthURL(opts Options) string {
	if url := strings.TrimSpace(opts.AgentAPIURL); url != "" {
		return url
	}
	addr := strings.TrimSpace(opts.Addr)
	if addr == "" {
		addr = "127.0.0.1:8790"
	}
	return "http://" + addr
}

func agentSystemdUnit(opts Options, binDir string) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=flashserver local control agent\n")
	b.WriteString("After=network-online.target flashserver.service\n")
	b.WriteString("Wants=network-online.target\n")
	// A control plane that exits is restarted forever; a control plane that
	// hangs is killed by the watchdog. Neither should leave the desktop without
	// a fallback for long.
	b.WriteString("StartLimitIntervalSec=0\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=notify\n")
	b.WriteString("NotifyAccess=main\n")
	b.WriteString("WatchdogSec=30\n")
	// The Agent's default lock is $FLASHCLI_HOME/runtime.lock. Without this,
	// systemd runs it with root's home while setup's --home points at the
	// service data dir, so the two would not share the cross-process lock.
	if opts.Home != "" {
		b.WriteString("Environment=FLASHCLI_HOME=" + opts.Home + "\n")
		b.WriteString("Environment=HOME=" + path.Dir(opts.Home) + "\n")
	}
	b.WriteString("ExecStart=" + path.Join(binDir, "flashserver-agent"))
	b.WriteString(" --listen " + opts.AgentListen)
	b.WriteString(" --control-file " + opts.AgentControlFile)
	if opts.AgentControlFileMode != "" {
		b.WriteString(" --control-file-mode " + opts.AgentControlFileMode)
	}
	if opts.AgentControlFileGroup != "" {
		b.WriteString(" --control-file-group " + opts.AgentControlFileGroup)
	}
	b.WriteString(" --service " + opts.ServiceName)
	b.WriteString(" --api-url " + agentHealthURL(opts))
	// Do not write --api-token here: the unit is world-readable and the token
	// grants full management API access. /health is auth-exempt, so the Agent
	// does not need it.
	// The Agent orchestrates install through the installed setup binary;
	// forward the install layout so it can run setup unattended.
	if opts.BinDir != "" {
		b.WriteString(" --install-bin-dir " + opts.BinDir)
	}
	if opts.Prefix != "" {
		b.WriteString(" --prefix " + opts.Prefix)
	}
	if opts.Home != "" {
		b.WriteString(" --home " + opts.Home)
	}
	if opts.User != "" {
		b.WriteString(" --user " + opts.User)
	}
	if opts.ConfigPath != "" {
		b.WriteString(" --config " + opts.ConfigPath)
	}
	if opts.Addr != "" {
		b.WriteString(" --addr " + opts.Addr)
	}
	if opts.MinCompatible != "" {
		b.WriteString(" --min-compatible " + opts.MinCompatible)
	}
	b.WriteString("\n")
	b.WriteString("Restart=always\n")
	b.WriteString("RestartSec=2\n")
	b.WriteString("LimitNOFILE=1048576\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	return b.String()
}
