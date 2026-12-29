-- name: ListChatMessages :many
SELECT
    m.id,
    m.chat_id,
    m.sender_id,
    CASE
        WHEN m.is_deleted_all = TRUE THEN ''
        ELSE m.content
    END AS content,
    m.is_edited,
    m.is_deleted_all,
    m.created_at
FROM messages m
INNER JOIN chats c
    ON c.chat_id = m.chat_id
    AND c.user_id = sqlc.arg(user_id)
LEFT JOIN deleted_messages dm
    ON dm.message_id = m.id
    AND dm.user_id = sqlc.arg(user_id)
WHERE m.chat_id = sqlc.arg(chat_id)
  AND dm.message_id IS NULL
  AND (sqlc.arg(before_id) = 0 OR m.id < sqlc.arg(before_id))
ORDER BY m.id DESC
LIMIT ?;

-- name: InsertMessageIgnore :execresult
INSERT IGNORE INTO messages (
    chat_id,
    sender_id,
    client_message_id,
    content
) VALUES (
    sqlc.arg(chat_id),
    sqlc.arg(sender_id),
    sqlc.arg(client_message_id),
    sqlc.arg(content)
);

-- name: GetMessageByClientID :one
SELECT id, chat_id, sender_id, content, is_edited, client_message_id, is_deleted_all, created_at
FROM messages
WHERE client_message_id = sqlc.arg(client_message_id);

-- name: UpdateMessageContent :execresult
UPDATE messages
SET content = sqlc.arg(content),
    is_edited = TRUE,
    updated_at = CURRENT_TIMESTAMP(6)
WHERE id = sqlc.arg(id)
  AND chat_id = sqlc.arg(chat_id)
  AND sender_id = sqlc.arg(sender_id)
  AND is_deleted_all = FALSE;

-- name: DeleteMessageForAll :execresult
UPDATE messages
SET is_deleted_all = TRUE,
    content = '',
    updated_at = CURRENT_TIMESTAMP(6)
WHERE id = sqlc.arg(id)
  AND chat_id = sqlc.arg(chat_id)
  AND sender_id = sqlc.arg(sender_id);

-- name: DeleteMessageForMe :execresult
INSERT IGNORE INTO deleted_messages (message_id, user_id)
SELECT m.id, c.user_id
FROM messages m
INNER JOIN chats c
    ON c.chat_id = m.chat_id
    AND c.user_id = sqlc.arg(user_id)
WHERE m.id = sqlc.arg(message_id)
  AND m.chat_id = sqlc.arg(chat_id);
