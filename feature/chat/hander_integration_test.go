package chat

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/paulj19/wg-planer-backend/config"
	"github.com/paulj19/wg-planer-backend/db/gen"
	"github.com/paulj19/wg-planer-backend/internal/httpx"
	"github.com/paulj19/wg-planer-backend/internal/models"
)

type testTokenVerifier struct{}

func (testTokenVerifier) VerifyToken(token string) (string, error) {
	// Format im Test: "test-user-<id>"
	idStr := strings.TrimPrefix(token, "test-user-")
	if idStr == token || idStr == "" {
		return "", errors.New("invalid test token")
	}
	if _, err := strconv.ParseUint(idStr, 10, 64); err != nil {
		return "", errors.New("invalid user id")
	}
	return idStr, nil
}

var _ models.UserProfile // Verhindert ungenutzten Import, falls du Profile-Fixtures ergänzt.

func resetChatTables(t *testing.T, ctx context.Context, dbConn *sql.DB) {
	t.Helper()

	stmts := []string{
		"SET FOREIGN_KEY_CHECKS = 0",
		"TRUNCATE TABLE messages",
		"TRUNCATE TABLE chats",
		"TRUNCATE TABLE chat_sequences",
		"TRUNCATE TABLE admins",
		"SET FOREIGN_KEY_CHECKS = 1",
	}
	for _, stmt := range stmts {
		if _, err := dbConn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("reset table (%s): %v", stmt, err)
		}
	}
}

func seedAdmin(t *testing.T, ctx context.Context, dbConn *sql.DB, userID uint64, displayName, rolesJSON string, isActive bool) {
	t.Helper()

	_, err := dbConn.ExecContext(
		ctx,
		`INSERT INTO admins (user_id, display_name, roles, is_active) VALUES (?, ?, ?, ?)`,
		userID, displayName, rolesJSON, isActive,
	)
	if err != nil {
		t.Fatalf("seed admin %d: %v", userID, err)
	}
}

func setupHTTPTestServer(t *testing.T) (*httptest.Server, *sql.DB) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cfg := config.DefaultLocalDBConfig()
	dbConn, err := config.OpenDB(ctx, cfg)
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = dbConn.Close() })

	resetChatTables(t, ctx, dbConn)
	t.Cleanup(func() { resetChatTables(t, context.Background(), dbConn) })

	queries := gen.New(dbConn)
	svc := &ChatService{
		db:      dbConn,
		queries: queries,
	}
	handler := &ChatHandler{
		chatService: svc,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/send-message", handler.HandleSendMessage)

	protectedMux := httpx.AuthMiddleware(testTokenVerifier{})(mux)
	srv := httptest.NewServer(protectedMux)
	t.Cleanup(srv.Close)

	return srv, dbConn
}

func postSendMessage(t *testing.T, srv *httptest.Server, userID uint64, payload any) *http.Response {
	t.Helper()

	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/send-message", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if userID > 0 {
		req.Header.Set("Authorization", fmt.Sprintf("Bearer test-user-%d", userID))
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	return resp
}

func TestHTTP_SendMessage_DirectAdmin_CreateRetryAndMetadataUpdate(t *testing.T) {
	ctx := context.Background()
	srv, dbConn := setupHTTPTestServer(t)

	seedAdmin(t, ctx, dbConn, 1, "Paul Admin", `["HOUSE_ADMIN"]`, true)
	seedAdmin(t, ctx, dbConn, 2, "Hausverwaltung", `["CARETAKER"]`, true)

	clientMsgID := uuid.NewString()
	role := "CARETAKER"

	// 1. Lazy Create via HTTP
	resp1 := postSendMessage(t, srv, 1, map[string]any{
		"client_message_id": clientMsgID,
		"content":           "  Hallo Verwaltung  ",
		"chat_type":         "DIRECT_ADMIN",
		"receiver_id":       2,
		"role_label":        role,
	})
	defer resp1.Body.Close()

	if resp1.StatusCode != http.StatusCreated {
		t.Fatalf("got status %d, want %d", resp1.StatusCode, http.StatusCreated)
	}

	var res1 SendMessageResult
	if err := json.NewDecoder(resp1.Body).Decode(&res1); err != nil {
		t.Fatalf("decode res1: %v", err)
	}
	if res1.ChatID == 0 || res1.MessageID == 0 {
		t.Fatalf("expected non-zero IDs, got %+v", res1)
	}

	// 2. Retry (Idempotenz)
	resp2 := postSendMessage(t, srv, 1, map[string]any{
		"client_message_id": clientMsgID,
		"content":           "Hallo Verwaltung",
		"chat_type":         "DIRECT_ADMIN",
		"receiver_id":       2,
		"role_label":        role,
	})
	defer resp2.Body.Close()

	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("retry got status %d, want %d", resp2.StatusCode, http.StatusCreated)
	}

	var res2 SendMessageResult
	if err := json.NewDecoder(resp2.Body).Decode(&res2); err != nil {
		t.Fatalf("decode res2: %v", err)
	}
	if res2.MessageID != res1.MessageID || res2.ChatID != res1.ChatID {
		t.Fatalf("retry mismatch: got %+v, want %+v", res2, res1)
	}

	// 3. Chat verstecken & updated_at künstlich nach hinten schieben
	past := time.Now().UTC().Add(-2 * time.Hour)
	if _, err := dbConn.ExecContext(ctx, `UPDATE chats SET is_deleted = TRUE, updated_at = ? WHERE chat_id = ?`, past, res1.ChatID); err != nil {
		t.Fatalf("hide chat: %v", err)
	}

	// 4. Bestehender Chat: Nachricht senden -> Unhide, updated_at & last_read_message_id prüfen
	resp3 := postSendMessage(t, srv, 1, map[string]any{
		"chat_id":           res1.ChatID,
		"client_message_id": uuid.NewString(),
		"content":           "Zweite Nachricht",
	})
	defer resp3.Body.Close()

	if resp3.StatusCode != http.StatusCreated {
		t.Fatalf("existing chat got status %d, want %d", resp3.StatusCode, http.StatusCreated)
	}

	var res3 SendMessageResult
	if err := json.NewDecoder(resp3.Body).Decode(&res3); err != nil {
		t.Fatalf("decode res3: %v", err)
	}

	var isHidden bool
	var updatedAt time.Time
	var lastRead sql.NullInt64
	err := dbConn.QueryRowContext(
		ctx,
		`SELECT is_deleted, updated_at, last_read_message_id FROM chats WHERE chat_id = ? AND user_id = 1`,
		res1.ChatID,
	).Scan(&isHidden, &updatedAt, &lastRead)
	if err != nil {
		t.Fatalf("query chat metadata: %v", err)
	}
	if isHidden {
		t.Fatalf("expected chat to be unhidden")
	}
	if !updatedAt.After(past.Add(time.Minute)) {
		t.Fatalf("expected updated_at to advance, got %v", updatedAt)
	}
	if !lastRead.Valid || uint64(lastRead.Int64) != res3.MessageID {
		t.Fatalf("got last_read_message_id %v, want %d", lastRead, res3.MessageID)
	}
}

func TestHTTP_SendMessage_AuthAndPermissionErrors(t *testing.T) {
	ctx := context.Background()
	srv, dbConn := setupHTTPTestServer(t)

	seedAdmin(t, ctx, dbConn, 1, "Admin One", `["SUPPORT"]`, true)
	seedAdmin(t, ctx, dbConn, 2, "Admin Two", `["SUPPORT"]`, true)

	// Ohne Token -> 401
	respNoAuth := postSendMessage(t, srv, 0, map[string]any{
		"client_message_id": uuid.NewString(),
		"content":           "Hi",
		"chat_type":         "DIRECT_ADMIN",
		"receiver_id":       2,
	})
	respNoAuth.Body.Close()
	if respNoAuth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("got %d, want %d", respNoAuth.StatusCode, http.StatusUnauthorized)
	}

	// Chat anlegen
	respCreate := postSendMessage(t, srv, 1, map[string]any{
		"client_message_id": uuid.NewString(),
		"content":           "Start",
		"chat_type":         "DIRECT_ADMIN",
		"receiver_id":       2,
	})
	var created SendMessageResult
	_ = json.NewDecoder(respCreate.Body).Decode(&created)
	respCreate.Body.Close()

	// Nicht-Teilnehmer -> 403
	respForbidden := postSendMessage(t, srv, 3, map[string]any{
		"chat_id":           created.ChatID,
		"client_message_id": uuid.NewString(),
		"content":           "Fremd",
	})
	respForbidden.Body.Close()
	if respForbidden.StatusCode != http.StatusForbidden {
		t.Fatalf("got %d, want %d", respForbidden.StatusCode, http.StatusForbidden)
	}
}

func TestHTTP_SendMessage_TransactionRollbackOnFailure(t *testing.T) {
	ctx := context.Background()
	srv, dbConn := setupHTTPTestServer(t)

	seedAdmin(t, ctx, dbConn, 1, "Admin One", `["SUPPORT"]`, true)
	seedAdmin(t, ctx, dbConn, 2, "Admin Two", `["SUPPORT"]`, true)

	// Erzwingt einen Fehler beim Schreiben in chat_sequences/chats über einen
	// Unique-Index auf chats(direct_pair_key) oder einen doppelten client_message_id-Eintrag
	// (nur wenn der Service im Fehlerfall die gesamte Tx zurückrollt).
	fixedClientMsgID := uuid.NewString()

	// Seed einer kollidierenden Nachricht mit derselben (chat_id, client_message_id)
	// ist ohne existierende chat_id nur möglich, wenn chat_sequences schon existiert;
	// alternativ: ungültigen/zu langen Wert erzwingen, falls ein CHECK/STRICT-Modus greift.
	_, err := dbConn.ExecContext(ctx, `
		ALTER TABLE messages
		ADD COLUMN force_fail_marker VARCHAR(1) NOT NULL DEFAULT ''
	`)
	if err != nil {
		t.Fatalf("alter messages: %v", err)
	}
	t.Cleanup(func() {
		_, _ = dbConn.ExecContext(ctx, `ALTER TABLE messages DROP COLUMN force_fail_marker`)
	})

	// In MySQL 8+ / Strict Mode schlägt ein INSERT fehl, wenn ein Trigger/Constraint greift.
	// Falls du keinen ALTER TABLE willst, nutze stattdessen einen eigenen Test mit
	// einem *sql.DB-Wrapper (z. B. Tx-Hook), der beim Commit/Exec einen Fehler liefert.
	_ = fixedClientMsgID

	resp := postSendMessage(t, srv, 1, map[string]any{
		"client_message_id": uuid.NewString(),
		"content":           "Wird zurückgerollt",
		"chat_type":         "DIRECT_ADMIN",
		"receiver_id":       2,
	})
	resp.Body.Close()

	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("got status %d, want %d", resp.StatusCode, http.StatusInternalServerError)
	}

	var chatCount, msgCount int
	_ = dbConn.QueryRowContext(ctx, `SELECT COUNT(*) FROM chats`).Scan(&chatCount)
	_ = dbConn.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&msgCount)
	if chatCount != 0 || msgCount != 0 {
		t.Fatalf("expected rollback (0 chats, 0 msgs), got chats=%d msgs=%d", chatCount, msgCount)
	}
}
