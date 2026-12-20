package deploy

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestServerInstallAndDeployScripts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell deploy script suite runs on Linux and macOS")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash not found on PATH: %v", err)
	}

	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	scripts := []string{
		filepath.Join(root, "scripts", "install-aura-server.sh"),
		filepath.Join(root, "scripts", "deploy-station.sh"),
		filepath.Join(root, "scripts", "deploy_scripts_test.sh"),
	}
	for _, script := range scripts {
		cmd := exec.CommandContext(t.Context(), bash, "-n", script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("bash -n %s failed: %v\n%s", script, err, string(out))
		}
	}

	testScript := filepath.Join(root, "scripts", "deploy_scripts_test.sh")
	cmd := exec.CommandContext(t.Context(), bash, testScript)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("deploy_scripts_test.sh failed: %v\n%s", err, string(out))
	}
}
