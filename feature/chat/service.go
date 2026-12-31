package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/paulj19/wg-planer-backend/db/gen"
)

type ChatService struct {
	db      *sql.DB
	queries *gen.Queries
}

var (
	ErrUnauthorized      = errors.New("unauthorized sender")
	ErrEmptyContent      = errors.New("message content cannot be empty")
	ErrInvalidClientID   = errors.New("invalid client_message_id")
	ErrGroupLazyCreate   = errors.New("group chats cannot be lazily created via /send-message")
	ErrInvalidChatType   = errors.New("invalid chat_type")
	ErrInvalidReceiver   = errors.New("invalid receiver_id")
	ErrForbidden         = errors.New("access denied or sender inactive")
	ErrRecipientInactive = errors.New("recipient is no longer active")
	ErrRecipientNotFound = errors.New("recipient not found")
	ErrInvalidRoleLabel  = errors.New("invalid role_label for this admin")
)

type SendMessageResult struct {
	ChatID          uint64    `json:"chat_id"`
	MessageID       uint64    `json:"message_id"`
	ClientMessageID string    `json:"client_message_id"`
	ChatType        string    `json:"chat_type"`
	DisplayName     string    `json:"display_name"`
	RoleLabel       *string   `json:"role_label"`
	CreatedAt       time.Time `json:"created_at"`
}

type SendMessageParams struct {
	SenderID        uint64
	ChatID          *uint64
	ClientMessageID string
	Content         string
	ChatType        string
	ReceiverID      *uint64
	RoleLabel       *string
}

type chatMeta struct {
	ChatID      uint64
	ChatType    string
	DisplayName string
	RoleLabel   *string
}

type receiverInfo struct {
	DisplayName string
}

type insertedMessage struct {
	ID              uint64
	ClientMessageID string
	CreatedAt       time.Time
	IsNew           bool
}

func (c *ChatService) SendMessage(ctx context.Context, params SendMessageParams) (SendMessageResult, error) {
	params.Content = strings.TrimSpace(params.Content)
	if err := validateSendMessageParams(params); err != nil {
		return SendMessageResult{}, err
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return SendMessageResult{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	qtx := c.queries.WithTx(tx)

	chat, err := resolveOrCreateChat(ctx, qtx, params)
	if err != nil {
		return SendMessageResult{}, err
	}

	inserted, err := insertMessageIdempotent(ctx, qtx, chat.ChatID, params)
	if err != nil {
		return SendMessageResult{}, err
	}

	if inserted.IsNew {
		if err := qtx.TouchChatAndUnhide(ctx, chat.ChatID); err != nil {
			return SendMessageResult{}, fmt.Errorf("touch chat and unhide: %w", err)
		}
		if err := qtx.UpdateLastReadMessageID(ctx, gen.UpdateLastReadMessageIDParams{
			ChatID:            chat.ChatID,
			UserID:            params.SenderID,
			LastReadMessageID: sql.NullInt64{Int64: int64(inserted.ID), Valid: true},
		}); err != nil {
			return SendMessageResult{}, fmt.Errorf("update last read message id: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return SendMessageResult{}, fmt.Errorf("commit tx: %w", err)
	}

	return SendMessageResult{
		ChatID:          chat.ChatID,
		MessageID:       inserted.ID,
		ClientMessageID: inserted.ClientMessageID,
		ChatType:        chat.ChatType,
		DisplayName:     chat.DisplayName,
		RoleLabel:       chat.RoleLabel,
		CreatedAt:       inserted.CreatedAt,
	}, nil
}

func resolveOrCreateChat(
	ctx context.Context,
	qtx *gen.Queries,
	params SendMessageParams,
) (chatMeta, error) {
	if params.ChatID != nil {
		return validateAndLoadExistingChat(ctx, qtx, *params.ChatID, params.SenderID)
	}

	receiverID := *params.ReceiverID
	minID, maxID := params.SenderID, receiverID
	if minID > maxID {
		minID, maxID = maxID, minID
	}
	pairKey := fmt.Sprintf("%d_%d", minID, maxID)

	existingChatID, err := qtx.FindDirectChatByPairKey(ctx, gen.FindDirectChatByPairKeyParams{
		DirectPairKey: sql.NullString{String: pairKey, Valid: true},
		UserID:        params.SenderID,
	})
	if err == nil {
		return validateAndLoadExistingChat(ctx, qtx, existingChatID, params.SenderID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return chatMeta{}, fmt.Errorf("find direct chat by pair key: %w", err)
	}

	receiver, err := validateNewDirectReceiver(ctx, qtx, params)
	if err != nil {
		return chatMeta{}, err
	}

	// Absender-Daten erst hier (bei neuem Chat) aus der DB bestimmen
	receiverChatType := gen.ChatsChatTypeDIRECT
	var senderDisplayName string
	var receiverRoleLabel sql.NullString

	senderAdmin, err := qtx.GetActiveAdminByUserID(ctx, params.SenderID)
	if err == nil {
		receiverChatType = gen.ChatsChatTypeDIRECTADMIN
		senderDisplayName = senderAdmin.DisplayName
		if firstRole, ok := firstRoleFromJSON(senderAdmin.Roles); ok {
			receiverRoleLabel = sql.NullString{String: firstRole, Valid: true}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return chatMeta{}, fmt.Errorf("check sender admin status: %w", err)
	}

	seqRes, err := qtx.CreateChatSequence(ctx)
	if err != nil {
		return chatMeta{}, fmt.Errorf("create chat sequence: %w", err)
	}
	newChatID, err := seqRes.LastInsertId()
	if err != nil {
		return chatMeta{}, fmt.Errorf("get last insert id for chat sequence: %w", err)
	}

	var senderRoleLabel sql.NullString
	if params.RoleLabel != nil && *params.RoleLabel != "" {
		senderRoleLabel = sql.NullString{String: *params.RoleLabel, Valid: true}
	}

	if err := qtx.InsertChatParticipant(ctx, gen.InsertChatParticipantParams{
		ChatID:        uint64(newChatID),
		UserID:        params.SenderID,
		ChatType:      gen.ChatsChatType(params.ChatType),
		GroupID:       sql.NullString{Valid: false},
		DirectPairKey: sql.NullString{String: pairKey, Valid: true},
		DisplayName:   receiver.DisplayName,
		RoleLabel:     senderRoleLabel,
		IsActive:      true,
	}); err != nil {
		return chatMeta{}, fmt.Errorf("insert sender chat participant: %w", err)
	}

	if err := qtx.InsertChatParticipant(ctx, gen.InsertChatParticipantParams{
		ChatID:        uint64(newChatID),
		UserID:        receiverID,
		ChatType:      receiverChatType,
		GroupID:       sql.NullString{Valid: false},
		DirectPairKey: sql.NullString{String: pairKey, Valid: true},
		DisplayName:   senderDisplayName,
		RoleLabel:     receiverRoleLabel,
		IsActive:      true,
	}); err != nil {
		return chatMeta{}, fmt.Errorf("insert receiver chat participant: %w", err)
	}

	return chatMeta{
		ChatID:      uint64(newChatID),
		ChatType:    params.ChatType,
		DisplayName: receiver.DisplayName,
		RoleLabel:   params.RoleLabel,
	}, nil
}

func validateAndLoadExistingChat(
	ctx context.Context,
	qtx *gen.Queries,
	chatID, senderID uint64,
) (chatMeta, error) {
	participant, err := qtx.GetChatParticipant(ctx, gen.GetChatParticipantParams{
		ChatID: chatID,
		UserID: senderID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return chatMeta{}, ErrForbidden
	}
	if err != nil {
		return chatMeta{}, fmt.Errorf("get chat participant: %w", err)
	}
	if !participant.IsActive {
		return chatMeta{}, ErrForbidden
	}

	if participant.ChatType == gen.ChatsChatTypeDIRECT || participant.ChatType == gen.ChatsChatTypeDIRECTADMIN {
		partnerActive, err := qtx.IsDirectPartnerActive(ctx, gen.IsDirectPartnerActiveParams{
			ChatID: chatID,
			UserID: senderID,
		})
		if errors.Is(err, sql.ErrNoRows) || !partnerActive {
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return chatMeta{}, fmt.Errorf("check direct partner active: %w", err)
			}
			return chatMeta{}, ErrRecipientInactive
		}
	}

	var roleLabel *string
	if participant.RoleLabel.Valid {
		val := participant.RoleLabel.String
		roleLabel = &val
	}

	return chatMeta{
		ChatID:      participant.ChatID,
		ChatType:    string(participant.ChatType),
		DisplayName: participant.DisplayName,
		RoleLabel:   roleLabel,
	}, nil
}

func validateNewDirectReceiver(
	ctx context.Context,
	qtx *gen.Queries,
	params SendMessageParams,
) (receiverInfo, error) {
	receiverID := *params.ReceiverID

	if params.ChatType == "DIRECT_ADMIN" {
		admin, err := qtx.GetActiveAdminByUserID(ctx, receiverID)
		if errors.Is(err, sql.ErrNoRows) {
			return receiverInfo{}, ErrRecipientNotFound
		}
		if err != nil {
			return receiverInfo{}, fmt.Errorf("get active admin: %w", err)
		}

		if params.RoleLabel != nil && *params.RoleLabel != "" {
			var roles []string
			if err := json.Unmarshal(admin.Roles, &roles); err != nil {
				return receiverInfo{}, fmt.Errorf("unmarshal admin roles: %w", err)
			}
			if !slices.Contains(roles, *params.RoleLabel) {
				return receiverInfo{}, ErrInvalidRoleLabel
			}
		}

		return receiverInfo{DisplayName: admin.DisplayName}, nil
	}

	return receiverInfo{}, errors.New("GetActiveUserProfile query not wired yet")
}

func firstRoleFromJSON(raw json.RawMessage) (string, bool) {
	var roles []string
	if err := json.Unmarshal(raw, &roles); err != nil || len(roles) == 0 {
		return "", false
	}
	return roles[0], true
}

func insertMessageIdempotent(
	ctx context.Context,
	qtx *gen.Queries,
	chatID uint64,
	params SendMessageParams,
) (insertedMessage, error) {
	res, err := qtx.InsertMessageIgnore(ctx, gen.InsertMessageIgnoreParams{
		ChatID:          chatID,
		SenderID:        params.SenderID,
		ClientMessageID: params.ClientMessageID,
		Content:         params.Content,
	})
	if err != nil {
		return insertedMessage{}, fmt.Errorf("insert message ignore: %w", err)
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return insertedMessage{}, fmt.Errorf("read rows affected: %w", err)
	}

	if rowsAffected == 0 {
		existing, err := qtx.GetMessageByClientID(ctx, params.ClientMessageID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return insertedMessage{}, fmt.Errorf("message conflict but not found by client_message_id: %w", err)
			}
			return insertedMessage{}, fmt.Errorf("get message by client id: %w", err)
		}

		return insertedMessage{
			ID:              existing.ID,
			ClientMessageID: existing.ClientMessageID,
			CreatedAt:       existing.CreatedAt,
			IsNew:           false,
		}, nil
	}

	lastID, err := res.LastInsertId()
	if err != nil {
		return insertedMessage{}, fmt.Errorf("get last insert id for message: %w", err)
	}

	return insertedMessage{
		ID:              uint64(lastID),
		ClientMessageID: params.ClientMessageID,
		CreatedAt:       time.Now().UTC(),
		IsNew:           true,
	}, nil
}

func validateSendMessageParams(params SendMessageParams) error {
	if params.SenderID == 0 {
		return ErrUnauthorized
	}

	if strings.TrimSpace(params.Content) == "" {
		return ErrEmptyContent
	}

	parsedUUID, err := uuid.Parse(params.ClientMessageID)
	if err != nil || parsedUUID.Version() != 4 {
		return ErrInvalidClientID
	}

	if params.ChatID != nil {
		return nil
	}

	switch params.ChatType {
	case "FLOOR", "ADMIN_GROUP":
		return ErrGroupLazyCreate
	case "DIRECT", "DIRECT_ADMIN":
	default:
		return ErrInvalidChatType
	}

	if params.ReceiverID == nil || *params.ReceiverID == 0 || *params.ReceiverID == params.SenderID {
		return ErrInvalidReceiver
	}

	return nil
}
