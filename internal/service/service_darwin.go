package service

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// PlistPath is where the LaunchAgent lives.
func PlistPath() (string, error) {
	h, err := home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, "Library", "LaunchAgents", Label+".plist"), nil
}

func domain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

// Install writes the plist and loads it. A previously loaded copy is booted
// out first so re-running picks up changes.
func Install(o Options, e Env) error {
	p, err := PlistPath()
	if err != nil {
		return err
	}
	if err := e.writeFile(p, LaunchdPlist(o)); err != nil {
		return err
	}
	e.tryRun("launchctl", "bootout", domain()+"/"+Label)
	// bootout returns before the old job is gone, and bootstrap fails
	// (I/O error 5) until it is: retry for a few seconds.
	for i := 0; ; i++ {
		err := e.run("launchctl", "bootstrap", domain(), p)
		if err == nil || i == 10 {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// Uninstall unloads the agent and removes the plist.
func Uninstall(e Env) error {
	p, err := PlistPath()
	if err != nil {
		return err
	}
	e.tryRun("launchctl", "bootout", domain()+"/"+Label)
	return e.remove(p)
}
