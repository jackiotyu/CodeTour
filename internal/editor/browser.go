package editor

import (
	"fmt"
	"os/exec"
	"runtime"
)

// OpenBrowser opens a local HTML file in the system default browser.
func OpenBrowser(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open browser on %s: %w", runtime.GOOS, err)
	}
	return nil
}
