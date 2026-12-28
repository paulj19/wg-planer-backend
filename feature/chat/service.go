type ChatService struct {
	db      *sql.DB
	queries *db.Queries
	// optional: notifier (Interface für WebSocket / Expo Push)
}
var (
	ErrUnauthorized     = errors.New("unauthorized sender")
	ErrEmptyContent     = errors.New("message content cannot be empty")
	ErrInvalidClientID  = errors.New("invalid client_message_id")
	ErrGroupLazyCreate  = errors.New("group chats cannot be lazily created via /send-message")
	ErrInvalidChatType  = errors.New("invalid chat_type")
	ErrInvalidReceiver  = errors.New("invalid receiver_id")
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
	SenderName      string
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
	Message db.Message
	IsNew   bool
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
		if err := qtx.UpdateLastReadMessageID(ctx, db.UpdateLastReadMessageIDParams{
			ChatID:            chat.ChatID,
			UserID:            params.SenderID,
			LastReadMessageID: sql.NullInt64{Int64: int64(inserted.Message.ID), Valid: true},
		}); err != nil {
			return SendMessageResult{}, fmt.Errorf("update last read message id: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return SendMessageResult{}, fmt.Errorf("commit tx: %w", err)
	}

	return SendMessageResult{
		ChatID:          chat.ChatID,
		MessageID:       inserted.Message.ID,
		ClientMessageID: inserted.Message.ClientMessageID,
		ChatType:        chat.ChatType,
		DisplayName:     chat.DisplayName,
		RoleLabel:       chat.RoleLabel,
		CreatedAt:       inserted.Message.CreatedAt,
	}, nil
}

func resolveOrCreateChat(
	ctx context.Context,
	qtx *db.Queries,
	params SendMessageParams,
) (chatMeta, error) {
	// Fall A: Bestehender Chat (chat_id wurde mitgeschickt)
	if params.ChatID != nil {
		return validateAndLoadExistingChat(ctx, qtx, *params.ChatID, params.SenderID)
	}

	// Fall B: chat_id == nil -> Zuerst prüfen, ob zwischen beiden Nutzern bereits ein 1:1-Chat existiert
	receiverID := *params.ReceiverID
	minID, maxID := params.SenderID, receiverID
	if minID > maxID {
		minID, maxID = maxID, minID
	}
	pairKey := fmt.Sprintf("%d_%d", minID, maxID)

	existingChatID, err := qtx.FindDirectChatByPairKey(ctx, db.FindDirectChatByPairKeyParams{
		DirectPairKey: sql.NullString{String: pairKey, Valid: true},
		UserID:        params.SenderID,
	})
	if err == nil {
		// Chat existiert schon -> genauso validieren & laden wie in Fall A
		return validateAndLoadExistingChat(ctx, qtx, existingChatID, params.SenderID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return chatMeta{}, fmt.Errorf("find direct chat by pair key: %w", err)
	}

	// Fall C: Wirklich neuer 1:1-Chat -> Empfänger-Daten laden & validieren
	receiver, err := validateNewDirectReceiver(ctx, qtx, params)
	if err != nil {
		return chatMeta{}, err
	}

	// Absender-Daten für die Gegenzeile des Empfängers bestimmen
	receiverChatType := db.ChatsChatTypeDIRECT
	senderDisplayName := params.SenderName
	var receiverRoleLabel sql.NullString

	senderAdmin, err := qtx.GetActiveAdminByUserID(ctx, params.SenderID)
	if err == nil {
		receiverChatType = db.ChatsChatTypeDIRECTADMIN
		senderDisplayName = senderAdmin.DisplayName
		if firstRole, ok := firstRoleFromJSON(senderAdmin.Roles); ok {
			receiverRoleLabel = sql.NullString{String: firstRole, Valid: true}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return chatMeta{}, fmt.Errorf("check sender admin status: %w", err)
	}

	// Neue chat_id aus chat_sequences erzeugen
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

	// 1. Zeile für den Absender anlegen (sieht den Namen des Empfängers)
	if err := qtx.InsertChatParticipant(ctx, db.InsertChatParticipantParams{
		ChatID:        uint64(newChatID),
		UserID:        params.SenderID,
		ChatType:      db.ChatsChatType(params.ChatType),
		GroupID:       sql.NullString{Valid: false},
		DirectPairKey: sql.NullString{String: pairKey, Valid: true},
		DisplayName:   receiver.DisplayName,
		RoleLabel:     senderRoleLabel,
		IsActive:      true,
	}); err != nil {
		return chatMeta{}, fmt.Errorf("insert sender chat participant: %w", err)
	}

	// 2. Gegenzeile für den Empfänger anlegen (sieht den Namen des Absenders)
	if err := qtx.InsertChatParticipant(ctx, db.InsertChatParticipantParams{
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

// Prüft Teilnehmer-Berechtigung und Partner-Status bei einem bestehenden Chat.
func validateAndLoadExistingChat(
	ctx context.Context,
	qtx *db.Queries,
	chatID, senderID uint64,
) (chatMeta, error) {
	participant, err := qtx.GetChatParticipant(ctx, db.GetChatParticipantParams{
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

	if participant.ChatType == db.ChatsChatTypeDIRECT || participant.ChatType == db.ChatsChatTypeDIRECTADMIN {
		partnerActive, err := qtx.IsDirectPartnerActive(ctx, db.IsDirectPartnerActiveParams{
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

// Prüft den Empfänger bei einem wirklich neuen 1:1-Chat.
func validateNewDirectReceiver(
	ctx context.Context,
	qtx *db.Queries,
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

	// DIRECT (Bewohner zu Bewohner):
	// Hier deine bestehende Query für user_profile einhängen, z. B.:
	// profile, err := qtx.GetActiveUserProfile(ctx, receiverID)
	// if errors.Is(err, sql.ErrNoRows) { return receiverInfo{}, ErrRecipientNotFound }
	// if err != nil { return receiverInfo{}, fmt.Errorf("get active user profile: %w", err) }
	// return receiverInfo{DisplayName: profile.DisplayName}, nil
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
	qtx *db.Queries,
	chatID uint64,
	params SendMessageParams,
) (insertedMessage, error) {
	res, err := qtx.InsertMessageIgnore(ctx, db.InsertMessageIgnoreParams{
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

	// Retry: Nachricht mit dieser client_message_id existiert bereits
	if rowsAffected == 0 {
		existing, err := qtx.GetMessageByClientID(ctx, params.ClientMessageID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return insertedMessage{}, fmt.Errorf("message conflict but not found by client_message_id: %w", err)
			}
			return insertedMessage{}, fmt.Errorf("get message by client id: %w", err)
		}

		return insertedMessage{
			Message: existing,
			IsNew:   false,
		}, nil
	}

	lastID, err := res.LastInsertId()
	if err != nil {
		return insertedMessage{}, fmt.Errorf("get last insert id for message: %w", err)
	}

	msgID := uint64(lastID)
	now := time.Now().UTC()

	return insertedMessage{
		Message: db.Message{
			ID:              msgID,
			ChatID:          chatID,
			SenderID:        params.SenderID,
			Content:         params.Content,
			ClientMessageID: params.ClientMessageID,
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		IsNew: true,
	}, nil
}

func validateSendMessageParams(params SendMessageParams) error {
	if params.SenderID == 0 || strings.TrimSpace(params.SenderName) == "" {
		return ErrUnauthorized
	}

	if strings.TrimSpace(params.Content) == "" {
		return ErrEmptyContent
	}

	parsedUUID, err := uuid.Parse(params.ClientMessageID)
	if err != nil || parsedUUID.Version() != 4 {
		return ErrInvalidClientID
	}

	// Bei bestehendem Chat (ChatID != nil) übernimmt die DB-Prüfung chat_type & Teilnehmer
	if params.ChatID != nil {
		return nil
	}

	// Bei neuem Chat (ChatID == nil) nur DIRECT und DIRECT_ADMIN erlauben
	switch params.ChatType {
	case "FLOOR", "ADMIN_GROUP":
		return ErrGroupLazyCreate
	case "DIRECT", "DIRECT_ADMIN":
		// erlaubt
	default:
		return ErrInvalidChatType
	}

	if params.ReceiverID == nil || *params.ReceiverID == 0 || *params.ReceiverID == params.SenderID {
		return ErrInvalidReceiver
	}

	return nil
}

