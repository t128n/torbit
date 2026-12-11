package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const taskName = "Torbit Bridge"

func installedExePath() (string, error) {
	if runtime.GOOS == "windows" {
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			if profile := os.Getenv("USERPROFILE"); profile != "" {
				base = filepath.Join(profile, ".local", "share")
			}
		}
		if base == "" {
			return "", fmt.Errorf("cannot determine install directory")
		}
		return filepath.Join(base, "Torbit", "Bridge", "bin", "torbit-bridge.exe"), nil
	}
	home := os.Getenv("HOME")
	if home == "" {
		return "", fmt.Errorf("HOME is not set")
	}
	return filepath.Join(home, ".local", "share", "bin", "torbit-bridge"), nil
}

func launchAgentPath() (string, error) {
	home := os.Getenv("HOME")
	if home == "" {
		return "", fmt.Errorf("HOME is not set")
	}
	return filepath.Join(home, "Library", "LaunchAgents", "dev.torbit.bridge.plist"), nil
}

func autostartDesktopPath() (string, error) {
	base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if base == "" {
		home := os.Getenv("HOME")
		if home != "" {
			base = filepath.Join(home, ".config")
		}
	}
	if base == "" {
		return "", fmt.Errorf("cannot determine XDG config dir")
	}
	return filepath.Join(base, "autostart", "torbit-bridge.desktop"), nil
}

func isInstalled() bool {
	exe, err := installedExePath()
	if err != nil {
		return false
	}
	if _, err := os.Stat(exe); err != nil {
		return false
	}
	switch runtime.GOOS {
	case "darwin":
		plist, err := launchAgentPath()
		if err != nil {
			return false
		}
		_, err = os.Stat(plist)
		return err == nil
	case "linux":
		desktop, err := autostartDesktopPath()
		if err != nil {
			return false
		}
		_, err = os.Stat(desktop)
		return err == nil
	case "windows":
		return exec.Command("schtasks.exe", "/Query", "/TN", taskName).Run() == nil
	}
	return false
}

func copySelfTo(dest string) error {
	current, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate current exe: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(dest), err)
	}
	same := false
	if a, err := filepath.EvalSymlinks(current); err == nil {
		if b, err := filepath.EvalSymlinks(dest); err == nil && a == b {
			same = true
		}
	}
	if same {
		return nil
	}
	tmp := dest + ".tmp"
	data, err := os.ReadFile(current)
	if err != nil {
		return fmt.Errorf("read %s: %w", current, err)
	}
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return fmt.Errorf("copy to %s: %w", tmp, err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmp, 0o755)
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("install %s: %w", dest, err)
	}
	return nil
}

func installSelf() (string, error) {
	dest, err := installedExePath()
	if err != nil {
		return "", err
	}
	if err := copySelfTo(dest); err != nil {
		return "", err
	}

	switch runtime.GOOS {
	case "darwin":
		plist, err := launchAgentPath()
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
			return "", fmt.Errorf("create %s: %w", filepath.Dir(plist), err)
		}
		body := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
			"<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n" +
			"<plist version=\"1.0\">\n" +
			"<dict>\n" +
			"  <key>Label</key>\n" +
			"  <string>dev.torbit.bridge</string>\n" +
			"  <key>ProgramArguments</key>\n" +
			"  <array>\n" +
			"    <string>" + dest + "</string>\n" +
			"  </array>\n" +
			"  <key>RunAtLoad</key>\n" +
			"  <true/>\n" +
			"</dict>\n" +
			"</plist>\n"
		if err := os.WriteFile(plist, []byte(body), 0o644); err != nil {
			return "", fmt.Errorf("write %s: %w", plist, err)
		}
		_ = exec.Command("launchctl", "unload", "-w", plist).Run()
		out, err := exec.Command("launchctl", "load", "-w", plist).CombinedOutput()
		if err != nil {
			if msg := strings.TrimSpace(string(out)); msg != "" {
				return "", fmt.Errorf("launchctl load failed: %s", msg)
			}
		}
	case "linux":
		desktop, err := autostartDesktopPath()
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(desktop), 0o755); err != nil {
			return "", fmt.Errorf("create %s: %w", filepath.Dir(desktop), err)
		}
		body := "[Desktop Entry]\nType=Application\nName=Torbit Mail Bridge\nExec=" + dest + "\nX-GNOME-Autostart-enabled=true\n"
		if err := os.WriteFile(desktop, []byte(body), 0o644); err != nil {
			return "", fmt.Errorf("write %s: %w", desktop, err)
		}
	case "windows":
		out, err := exec.Command("schtasks.exe", "/Create", "/TN", taskName, "/SC", "ONLOGON", "/TR", "\""+dest+"\"", "/F").CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("schtasks failed: %s", strings.TrimSpace(string(out)))
		}
	}

	return dest, nil
}

func uninstallSelf() error {
	switch runtime.GOOS {
	case "darwin":
		if plist, err := launchAgentPath(); err == nil {
			if _, statErr := os.Stat(plist); statErr == nil {
				_ = exec.Command("launchctl", "unload", "-w", plist).Run()
				if err := os.Remove(plist); err != nil {
					return fmt.Errorf("remove %s: %w", plist, err)
				}
			}
		}
	case "linux":
		if desktop, err := autostartDesktopPath(); err == nil {
			if _, statErr := os.Stat(desktop); statErr == nil {
				if err := os.Remove(desktop); err != nil {
					return fmt.Errorf("remove %s: %w", desktop, err)
				}
			}
		}
	case "windows":
		_ = exec.Command("schtasks.exe", "/Delete", "/TN", taskName, "/F").Run()
	}

	if dest, err := installedExePath(); err == nil {
		if _, statErr := os.Stat(dest); statErr == nil {
			if err := os.Remove(dest); err != nil {
				return fmt.Errorf("remove %s: %w", dest, err)
			}
		}
	}
	return nil
}
