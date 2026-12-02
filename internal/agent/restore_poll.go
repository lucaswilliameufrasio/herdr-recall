package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"herdr-recall/internal/contract"
)

// ApplyRemoteRestores claims at most one request and runs it locally.
// The server does not execute Herdr. A nil runner uses the herdr binary.
func ApplyRemoteRestores(ctx context.Context, api, token string, client *http.Client, run Runner) (int, error) {
	if !tokenOK(token) {
		return 0, errDelivery
	}
	base, err := CanonicalAPI(api)
	if err != nil {
		return 0, errDelivery
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: refuseRedirect}
	} else {
		copied := *client
		copied.CheckRedirect = refuseRedirect
		client = &copied
	}
	if run == nil {
		run = runHerdrCommand
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/restores", nil)
	if err != nil {
		return 0, errDelivery
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := client.Do(request)
	if err != nil {
		return 0, errDelivery
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return 0, errDelivery
	}
	var body struct {
		Requests []struct {
			ID      string            `json:"id"`
			Session string            `json:"session"`
			Desk    contract.Snapshot `json:"desk"`
		} `json:"requests"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, snapshotReadLimit))
	if err := decoder.Decode(&body); err != nil {
		return 0, errDelivery
	}
	acted := 0
	for _, item := range body.Requests {
		if acted == 1 {
			break
		}
		_, restoreErr := Restore(ctx, item.Session, item.Desk, false, run)
		status := "done"
		if restoreErr != nil {
			status = "failed"
		}
		if err := reportRestore(ctx, client, base, token, item.ID, status); err != nil {
			return acted, err
		}
		acted++
	}
	return acted, nil
}

func reportRestore(ctx context.Context, client *http.Client, api, token, id, status string) error {
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		return errDelivery
	}
	payload, err := json.Marshal(map[string]string{"status": status})
	if err != nil {
		return errDelivery
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/v1/restores/"+id, bytes.NewReader(payload))
	if err != nil {
		return errDelivery
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := client.Do(request)
	if err != nil {
		return errDelivery
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
	if response.StatusCode != http.StatusNoContent {
		return errors.New("restauração não confirmada")
	}
	return nil
}

const snapshotReadLimit = 300 << 10

func herdrCommandAllowed(argv []string) bool {
	if len(argv) < 2 || argv[0] != "herdr" {
		return false
	}
	for _, arg := range argv {
		if arg == "" || strings.ContainsRune(arg, 0) {
			return false
		}
	}
	return true
}

func runHerdrCommand(ctx context.Context, argv []string) ([]byte, error) {
	if !herdrCommandAllowed(argv) {
		return nil, errors.New("comando recusado")
	}
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = nil
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}
