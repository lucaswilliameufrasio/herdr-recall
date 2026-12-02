package deploy_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestComposePublishesLoopbackOnly(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatal("docker ausente")
	}
	base := renderCompose(t, "compose.yaml")
	ports := base.Services["recall"].Ports
	if len(ports) != 1 {
		t.Fatalf("portas: %d", len(ports))
	}
	if ports[0].HostIP != "127.0.0.1" || ports[0].Target != 8788 || ports[0].Published != "8788" {
		t.Fatalf("publicação: %+v", ports[0])
	}
	env := base.Services["recall"].Environment
	if _, ok := env["RECALL_SETUP_TOKEN"]; ok {
		t.Fatal("token de setup no ambiente")
	}
	if env["RECALL_SETUP_TOKEN_FILE"] != "/data/setup-token" {
		t.Fatal("caminho do token")
	}
	overlay := renderCompose(t, "compose.yaml", "compose.rede.yaml")
	if len(overlay.Services["recall"].Ports) != 0 {
		t.Fatalf("overlay publicou porta: %+v", overlay.Services["recall"].Ports)
	}
}

type composeFile struct {
	Services map[string]struct {
		Ports []struct {
			HostIP    string `json:"host_ip"`
			Target    int    `json:"target"`
			Published string `json:"published"`
		} `json:"ports"`
		Environment map[string]string `json:"environment"`
	} `json:"services"`
}

func renderCompose(t *testing.T, files ...string) composeFile {
	t.Helper()
	args := []string{"compose"}
	for _, file := range files {
		args = append(args, "-f", file)
	}
	args = append(args, "config", "--format", "json")
	cmd := exec.Command("docker", args...)
	cmd.Env = append(os.Environ(),
		"RECALL_IMAGE=sha256:"+strings.Repeat("a", 64),
		"RECALL_DATA_DIR=/var/lib/herdr-recall",
	)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal("compose config")
	}
	var rendered composeFile
	if err := json.Unmarshal(out, &rendered); err != nil {
		t.Fatal("json do compose")
	}
	return rendered
}
