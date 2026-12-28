package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"

	"zmora/internal/name"
)

const unit = name.Command + ".service"

// unitText is the service. KillMode=process leaves the hand alone when the daemon
// crashes: running commands finish and the restarted daemon takes them up again. On
// an ordinary stop the daemon ends the hand itself.
func unitText(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`).Replace(a) + `"`
	}
	return `[Unit]
Description=` + name.App + `
After=network-online.target
StartLimitIntervalSec=0

[Service]
ExecStart=` + strings.Join(q, " ") + `
Restart=on-failure
RestartSec=2
KillMode=process
TimeoutStopSec=60

[Install]
WantedBy=default.target
`
}

func systemctl(args ...string) error {
	c := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	c.Env = os.Environ()
	if os.Getenv("XDG_RUNTIME_DIR") == "" { // as over ssh or from cron
		c.Env = append(c.Env, fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", os.Getuid()))
	}
	out, err := c.CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl --user %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// service makes "up" start with the machine, or undoes that. Data is never touched.
func service(what string, up []string) error {
	conf, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	file := filepath.Join(conf, "systemd", "user", unit)
	switch what {
	case "install":
		self, err := os.Executable()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(file, []byte(unitText(append([]string{self, "up"}, up...))), 0o644); err != nil {
			return err
		}
		if err := errors.Join(systemctl("daemon-reload"), systemctl("enable", unit), systemctl("restart", unit)); err != nil {
			return err
		}
		fmt.Printf("%s runs %s and starts it again if it fails\n", file, self)
		if u, err := user.Current(); err == nil {
			if _, err := os.Stat("/var/lib/systemd/linger/" + u.Username); err != nil {
				fmt.Printf("It stops when you sign out of this machine. To keep it running: loginctl enable-linger %s\n", u.Username)
			}
		}
		return nil
	case "remove":
		if _, err := os.Stat(file); err != nil {
			return fmt.Errorf("it is not installed: %w", err)
		}
		if err := systemctl("disable", "--now", unit); err != nil {
			return err
		}
		if err := errors.Join(os.Remove(file), systemctl("daemon-reload")); err != nil {
			return err
		}
		fmt.Println("stopped and removed; your data is still there")
		return nil
	}
	return errors.New("service install|remove")
}
