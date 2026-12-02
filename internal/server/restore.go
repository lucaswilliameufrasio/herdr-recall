package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"herdr-recall/internal/contract"
	"herdr-recall/internal/web"
)

const restoreQueueLimit = 5

var (
	errRestoreMissing = errors.New("restauração ausente")
	errRestoreRevoked = errors.New("agente revogado")
	errRestoreLimited = errors.New("muitas restaurações")
	errRestoreState   = errors.New("estado da restauração")
)

type restoreJob struct {
	ID      string            `json:"id"`
	Session string            `json:"session"`
	Desk    contract.Snapshot `json:"desk"`
}

func (s *Store) QueueRestore(deviceID, bootID, session string, now time.Time) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var revoked sql.NullString
	err = tx.QueryRow(`SELECT revoked_at FROM devices WHERE id=?`, deviceID).Scan(&revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errRestoreMissing
	}
	if err != nil {
		return "", err
	}
	if revoked.Valid {
		return "", errRestoreRevoked
	}
	var payload string
	err = tx.QueryRow(`SELECT payload FROM snapshots WHERE device_id=? AND boot_id=?`, deviceID, bootID).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errRestoreMissing
	}
	if err != nil {
		return "", err
	}
	if _, err := contract.ValidateSnapshot([]byte(payload)); err != nil {
		return "", errRestoreMissing
	}
	var pending int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM restore_requests WHERE device_id=? AND status IN ('pending', 'claimed')`, deviceID).Scan(&pending); err != nil {
		return "", err
	}
	if pending >= restoreQueueLimit {
		return "", errRestoreLimited
	}
	id, err := randomHex(16)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(`INSERT INTO restore_requests
		(id, device_id, boot_id, session_name, status, created_at)
		VALUES (?, ?, ?, ?, 'pending', ?)`, id, deviceID, bootID, session, stamp(now)); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Store) ClaimRestore(deviceID string, now time.Time) (restoreJob, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return restoreJob{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	for {
		var id, session, boot string
		err := tx.QueryRow(`SELECT id, session_name, boot_id FROM restore_requests
			WHERE device_id=? AND status='pending' ORDER BY created_at, id LIMIT 1`, deviceID).Scan(&id, &session, &boot)
		if errors.Is(err, sql.ErrNoRows) {
			if err := tx.Commit(); err != nil {
				return restoreJob{}, false, err
			}
			return restoreJob{}, false, nil
		}
		if err != nil {
			return restoreJob{}, false, err
		}
		var payload string
		err = tx.QueryRow(`SELECT payload FROM snapshots WHERE device_id=? AND boot_id=?`, deviceID, boot).Scan(&payload)
		desk, deskErr := contract.ValidateSnapshot([]byte(payload))
		if errors.Is(err, sql.ErrNoRows) || (err == nil && deskErr != nil) {
			result, updateErr := tx.Exec(`UPDATE restore_requests SET status='failed', finished_at=? WHERE id=? AND status='pending'`, stamp(now), id)
			if updateErr != nil {
				return restoreJob{}, false, updateErr
			}
			count, countErr := result.RowsAffected()
			if countErr != nil || count != 1 {
				return restoreJob{}, false, errRestoreState
			}
			continue
		}
		if err != nil {
			return restoreJob{}, false, err
		}
		result, err := tx.Exec(`UPDATE restore_requests SET status='claimed' WHERE id=? AND device_id=? AND status='pending'`, id, deviceID)
		if err != nil {
			return restoreJob{}, false, err
		}
		count, err := result.RowsAffected()
		if err != nil || count != 1 {
			return restoreJob{}, false, errRestoreState
		}
		if err := tx.Commit(); err != nil {
			return restoreJob{}, false, err
		}
		return restoreJob{ID: id, Session: session, Desk: desk}, true, nil
	}
}

func (s *Store) FinishRestore(deviceID, id, status string, now time.Time) error {
	if status != "done" && status != "failed" {
		return errRestoreState
	}
	result, err := s.db.Exec(`UPDATE restore_requests SET status=?, finished_at=?
		WHERE id=? AND device_id=? AND status='claimed'`, status, stamp(now), id, deviceID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 1 {
		return nil
	}
	var current string
	err = s.db.QueryRow(`SELECT status FROM restore_requests WHERE id=? AND device_id=?`, id, deviceID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return errRestoreMissing
	}
	if err != nil {
		return err
	}
	if current == status {
		return nil
	}
	return errRestoreState
}

func (s *Store) restoreNote(deviceID string) (string, error) {
	var status, session string
	err := s.db.QueryRow(`SELECT status, session_name FROM restore_requests
		WHERE device_id=? ORDER BY created_at DESC, id DESC LIMIT 1`, deviceID).Scan(&status, &session)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	switch status {
	case "pending":
		return "Restauração de " + session + " pedida. O agente ainda não buscou.", nil
	case "claimed":
		return "Restauração de " + session + " em andamento no agente.", nil
	case "done":
		return "Restauração de " + session + " concluída pelo agente.", nil
	case "failed":
		return "A restauração de " + session + " falhou no agente. O servidor não executou o Herdr.", nil
	default:
		return "", nil
	}
}

func (s *Server) queueRestore(w http.ResponseWriter, r *http.Request) {
	_, csrf, ok := s.operator(w, r)
	if !ok {
		return
	}
	if !s.requireCSRF(w, r, csrf) {
		return
	}
	session, boot, ok := s.restoreFields(w, r)
	if !ok {
		return
	}
	deviceID := r.PathValue("id")
	if session == "default" || !contract.SessionNameOK(session) || boot == "" {
		s.rejectRestore(w, r, deviceID)
		return
	}
	id, err := s.store.QueueRestore(deviceID, boot, session, s.now())
	if errors.Is(err, errRestoreMissing) {
		writeError(w, statusNotFound, codeNotFound, nil)
		return
	}
	if errors.Is(err, errRestoreRevoked) {
		writeError(w, statusForbidden, codeForbidden, nil)
		return
	}
	if errors.Is(err, errRestoreLimited) {
		writeError(w, statusTooMany, codeRateLimited, nil)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		var buf strings.Builder
		if err := web.RenderRestoreQueued(&buf, csrf, deviceID, session); err != nil {
			s.panelError(w, csrf)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(statusCreated)
		_, _ = w.Write([]byte(buf.String()))
		return
	}
	writeJSON(w, statusCreated, map[string]string{"id": id, "status": "pending"})
}

func (s *Server) restoreFields(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		return r.PostFormValue("session"), r.PostFormValue("boot"), true
	}
	raw, ok := readLimited(w, r, smallMax)
	if !ok {
		return "", "", false
	}
	var body struct {
		Session string `json:"session"`
		Boot    string `json:"boot"`
	}
	if err := decodeObject(raw, &body); err != nil {
		writeError(w, StatusUnprocessable, codeInvalidParams, []contract.FieldError{{
			Field:   "body",
			Message: "json inválido",
		}})
		return "", "", false
	}
	return body.Session, body.Boot, true
}

func (s *Server) rejectRestore(w http.ResponseWriter, r *http.Request, deviceID string) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		writeHTML(w, StatusUnprocessable, `<!DOCTYPE html><meta charset="utf-8"><p role="alert">A sessão do Herdr não serve. Nada foi executado.</p><p><a href="/maquinas/`+htmlEscape(deviceID)+`">Voltar à máquina</a></p>`)
		return
	}
	writeError(w, StatusUnprocessable, codeInvalidParams, []contract.FieldError{{
		Field:   "session",
		Message: "use um nome de 1 a 64 letras, números, hífen ou sublinhado; default é recusado",
	}})
}

func htmlEscape(value string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;").Replace(value)
}

func (s *Server) listRestores(w http.ResponseWriter, r *http.Request) {
	device, ok := s.authorizeDevice(w, r)
	if !ok {
		return
	}
	job, found, err := s.store.ClaimRestore(device.ID, s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"requests": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"requests": []restoreJob{{ID: job.ID, Session: job.Session, Desk: job.Desk}},
	})
}

func (s *Server) finishRestore(w http.ResponseWriter, r *http.Request) {
	device, ok := s.authorizeDevice(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		writeError(w, statusNotFound, codeNotFound, nil)
		return
	}
	raw, ok := readLimited(w, r, smallMax)
	if !ok {
		return
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := decodeObject(raw, &body); err != nil {
		writeError(w, StatusUnprocessable, codeInvalidParams, []contract.FieldError{{
			Field:   "body",
			Message: "json inválido",
		}})
		return
	}
	err := s.store.FinishRestore(device.ID, id, body.Status, s.now())
	if errors.Is(err, errRestoreMissing) {
		writeError(w, statusNotFound, codeNotFound, nil)
		return
	}
	if errors.Is(err, errRestoreState) {
		writeError(w, http.StatusConflict, "RESTORE_STATE", nil)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
