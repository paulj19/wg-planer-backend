-- name: CreateChatSequence :execresult
INSERT INTO chat_sequences () VALUES ();

-- name: InsertChatParticipant :exec
INSERT IGNORE INTO chats (
    chat_id,
    user_id,
    chat_type,
    group_id,
    direct_pair_key,
    display_name,
    role_label,
    is_active
) VALUES (
    sqlc.arg(chat_id),
    sqlc.arg(user_id),
    sqlc.arg(chat_type),
    sqlc.narg(group_id),
    sqlc.narg(direct_pair_key),
    sqlc.arg(display_name),
    sqlc.narg(role_label),
    sqlc.arg(is_active)
);

-- name: TouchChatAndUnhide :exec
UPDATE chats
SET updated_at = CURRENT_TIMESTAMP(6),
    is_deleted = FALSE
WHERE chat_id = sqlc.arg(chat_id)
  AND is_active = TRUE;

-- name: UpdateLastReadMessageID :exec
UPDATE chats
SET last_read_message_id = GREATEST(COALESCE(last_read_message_id, 0), sqlc.arg(last_read_message_id))
WHERE chat_id = sqlc.arg(chat_id)
  AND user_id = sqlc.arg(user_id);
