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
	b.WriteString("Wants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	if opts.User != "" && opts.User != "root" {
		b.WriteString("User=" + opts.User + "\n")
	}
	b.WriteString("Environment=FLASHCLI_HOME=" + opts.Home + "\n")
	if opts.DeviceID != "" {
		b.WriteString("Environment=FLASHCLI_DEVICE_ID=" + opts.DeviceID + "\n")
	}
	if opts.PathEnv != "" {
		b.WriteString("Environment=PATH=" + opts.PathEnv + "\n")
	}
	if opts.Home != "" {
		b.WriteString("Environment=HOME=" + path.Dir(opts.Home) + "\n")
	}
	b.WriteString("ExecStart=" + path.Join(binDir, "flashserver") + " --config " + opts.ConfigPath + "\n")
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=3\n")
	b.WriteString("LimitNOFILE=1048576\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	return b.String()
}

// agentSystemdUnit is the local control plane unit. The agent runs as root so
// it can control the flashserver unit through systemd; the loopback API is
// protected by the token written to AgentControlFile.
func agentSystemdUnit(opts Options, binDir string) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=flashserver local control agent\n")
	b.WriteString("After=network-online.target flashserver.service\n")
	b.WriteString("Wants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString("ExecStart=" + path.Join(binDir, "flashserver-agent"))
	b.WriteString(" --listen " + opts.AgentListen)
	b.WriteString(" --control-file " + opts.AgentControlFile)
	b.WriteString(" --service " + opts.ServiceName)
	b.WriteString(" --api-url " + opts.AgentAPIURL)
	if opts.Token != "" {
		b.WriteString(" --api-token " + opts.Token)
	}
	b.WriteString("\n")
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=3\n")
	b.WriteString("LimitNOFILE=1048576\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	return b.String()
}
