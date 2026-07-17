//go:build windows

package winproc

import (
	"os/exec"
	"testing"
)

func TestHideSetsNoWindowFlags(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("wsl.exe", "--status")
	Hide(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr not set")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Error("HideWindow flag not set")
	}
	if cmd.SysProcAttr.CreationFlags != 0x08000000 {
		t.Errorf("CreationFlags = %#x, want CREATE_NO_WINDOW (0x08000000)", cmd.SysProcAttr.CreationFlags)
	}
}
