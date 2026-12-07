package deploy_test

import (
	"os"
	"os/exec"
	"testing"
)

func TestPublishReleaseImageRejectsAnInvalidTag(t *testing.T) {
	for _, tag := range []string{"", "latest", "v0.5", "v0.5.0-rc.1"} {
		cmd := exec.Command("sh", "publish-release-image.sh")
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"TAG=" + tag,
			"GITHUB_REPOSITORY=example/herdr-recall",
			"GITHUB_TOKEN=synthetic",
		}
		if err := cmd.Run(); err == nil {
			t.Fatalf("tag %q foi aceita", tag)
		}
	}
}
