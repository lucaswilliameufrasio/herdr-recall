package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"time"
	"unicode"
	"unicode/utf8"
)

type accessNote struct {
	DeviceID   string
	SnapshotID string
	BootID     string
}

type accessKey struct{}

func noteAccess(r *http.Request, deviceID, snapshotID, bootID string) {
	note, ok := r.Context().Value(accessKey{}).(*accessNote)
	if !ok || note == nil {
		return
	}
	if deviceID != "" {
		note.DeviceID = accessID(deviceID)
	}
	if snapshotID != "" {
		note.SnapshotID = accessID(snapshotID)
	}
	if bootID != "" {
		note.BootID = accessID(bootID)
	}
}

func accessID(value string) string {
	if value == "" || utf8.RuneCountInString(value) > 80 {
		return ""
	}
	for _, char := range value {
		if char > unicode.MaxASCII {
			return ""
		}
		if unicode.IsLetter(char) || unicode.IsDigit(char) || char == '-' || char == '_' {
			continue
		}
		return ""
	}
	return value
}

type statusCapture struct {
	http.ResponseWriter
	status int
	bytes  int
	wrote  bool
}

func (w *statusCapture) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.status = status
	w.wrote = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusCapture) Write(payload []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(payload)
	w.bytes += n
	return n, err
}

func (s *Server) logAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		note := &accessNote{}
		r = r.WithContext(context.WithValue(r.Context(), accessKey{}, note))
		capture := &statusCapture{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(capture, r)
		s.writeAccess(r, capture, note)
	})
}

type accessLine struct {
	TS         string `json:"ts"`
	Level      string `json:"level"`
	Msg        string `json:"msg"`
	DeviceID   string `json:"device_id,omitempty"`
	SnapshotID string `json:"snapshot_id,omitempty"`
	Status     int    `json:"status"`
	Bytes      int    `json:"bytes"`
	BootID     string `json:"boot_id,omitempty"`
}

func (s *Server) writeAccess(r *http.Request, capture *statusCapture, note *accessNote) {
	msg := r.Pattern
	if msg == "" {
		msg = "unmatched"
	}
	level := "info"
	if capture.status >= 500 {
		level = "error"
	}
	line := accessLine{
		TS:         s.now().UTC().Format(time.RFC3339Nano),
		Level:      level,
		Msg:        msg,
		DeviceID:   note.DeviceID,
		SnapshotID: note.SnapshotID,
		Status:     capture.status,
		Bytes:      capture.bytes,
		BootID:     note.BootID,
	}
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(line); err != nil {
		return
	}
	out := s.accessOut
	if out == nil {
		out = os.Stdout
	}
	s.accessMu.Lock()
	_, _ = out.Write(buf.Bytes())
	s.accessMu.Unlock()
}
