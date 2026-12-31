package chat

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/paulj19/wg-planer-backend/internal/httpx"
	"github.com/paulj19/wg-planer-backend/internal/logger"
)

type ChatHandler struct {
	chatService *ChatService
}

type sendMessageRequest struct {
	ChatID          *uint64 `json:"chat_id"`
	ClientMessageID string  `json:"client_message_id"`
	Content         string  `json:"content"`
	ChatType        string  `json:"chat_type"`
	ReceiverID      *uint64 `json:"receiver_id"`
	RoleLabel       *string `json:"role_label"`
}

func (h *ChatHandler) HandleSendMessage(w http.ResponseWriter, r *http.Request) {
	httpx.CORS(w)

	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.WriteHeader(http.StatusOK)
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rawUserID, ok := r.Context().Value(httpx.UserIDKey).(string)
	if !ok || rawUserID == "" {
		http.Error(w, "Error getting userID from context", http.StatusInternalServerError)
		return
	}

	senderID, err := strconv.ParseUint(rawUserID, 10, 64)
	if err != nil || senderID == 0 {
		http.Error(w, "Invalid userID in token", http.StatusUnauthorized)
		return
	}

	var req sendMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON request body", http.StatusBadRequest)
		return
	}

	result, err := h.chatService.SendMessage(r.Context(), SendMessageParams{
		SenderID:        senderID,
		ChatID:          req.ChatID,
		ClientMessageID: req.ClientMessageID,
		Content:         req.Content,
		ChatType:        req.ChatType,
		ReceiverID:      req.ReceiverID,
		RoleLabel:       req.RoleLabel,
	})
	if err != nil {
		writeSendMessageError(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(result)
}

func writeSendMessageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrUnauthorized):
		http.Error(w, err.Error(), http.StatusUnauthorized)
	case errors.Is(err, ErrEmptyContent),
		errors.Is(err, ErrInvalidClientID),
		errors.Is(err, ErrGroupLazyCreate),
		errors.Is(err, ErrInvalidChatType),
		errors.Is(err, ErrInvalidReceiver),
		errors.Is(err, ErrInvalidRoleLabel):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrForbidden),
		errors.Is(err, ErrRecipientInactive):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, ErrRecipientNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		logger.Logger.Error("send-message failed", "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}
