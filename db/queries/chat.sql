-- name: CountTotalUnreadMessages :one
SELECT COUNT(*) AS unread_messages_count
FROM messages m
INNER JOIN chats c
    ON c.chat_id = m.chat_id
    AND c.user_id = sqlc.arg(user_id)
WHERE c.is_deleted = FALSE
  AND c.is_active = TRUE
  AND m.sender_id != c.user_id
  AND m.is_deleted_all = FALSE
  AND m.id > COALESCE(c.last_read_message_id, 0);

-- name: ListUserChats :many
SELECT 
    c.chat_id,
    c.user_id,
    c.chat_type,
    c.group_id,
    c.display_name,
    c.role_label,
    c.updated_at,
    CAST(
        CASE 
            WHEN c.chat_type IN ('FLOOR', 'ADMIN_GROUP') THEN 1
            ELSE COALESCE((
                SELECT p.is_active 
                FROM chats p 
                WHERE p.chat_id = c.chat_id AND p.user_id != c.user_id 
                LIMIT 1
            ), 0)
        END AS UNSIGNED
    ) AS is_partner_active,
    (
        SELECT COUNT(*) 
        FROM messages m 
        WHERE m.chat_id = c.chat_id 
          AND m.sender_id != c.user_id 
          AND m.is_deleted_all = FALSE
          AND m.id > COALESCE(c.last_read_message_id, 0)
    ) AS unread_count,
    lm.id AS last_msg_id,
    lm.sender_id AS last_msg_sender_id,
    CASE WHEN lm.is_deleted_all = TRUE THEN '' ELSE COALESCE(lm.content, '') END AS last_msg_content,
    COALESCE(lm.is_deleted_all, FALSE) AS last_msg_deleted_all,
    lm.created_at AS last_msg_created_at
FROM chats c
LEFT JOIN messages lm ON lm.id = (
    SELECT m2.id 
    FROM messages m2 
    LEFT JOIN deleted_messages dm 
        ON dm.message_id = m2.id AND dm.user_id = c.user_id
    WHERE m2.chat_id = c.chat_id 
      AND dm.message_id IS NULL
    ORDER BY m2.id DESC 
    LIMIT 1
)
WHERE c.user_id = sqlc.arg(user_id)
  AND c.is_deleted = FALSE
  AND (sqlc.narg(before_updated_at) IS NULL OR c.updated_at < sqlc.narg(before_updated_at))
ORDER BY c.updated_at DESC
LIMIT ?;

-- name: GetChatParticipant :one
SELECT chat_id, user_id, chat_type, group_id, display_name, role_label, is_active, last_read_message_id, is_deleted
FROM chats
WHERE chat_id = sqlc.arg(chat_id)
  AND user_id = sqlc.arg(user_id);

-- name: IsDirectPartnerActive :one
SELECT is_active
FROM chats
WHERE chat_id = sqlc.arg(chat_id)
  AND user_id != sqlc.arg(user_id)
LIMIT 1;

-- name: FindDirectChatByPairKey :one
SELECT chat_id
FROM chats
WHERE direct_pair_key = sqlc.arg(direct_pair_key)
  AND user_id = sqlc.arg(user_id)
LIMIT 1;

-- name: FindGroupChatByTypeAndGroupID :one
SELECT chat_id, display_name
FROM chats
WHERE chat_type = sqlc.arg(chat_type)
  AND group_id = sqlc.arg(group_id)
LIMIT 1;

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

-- name: SoftDeleteChatForUser :execresult
UPDATE chats
SET is_deleted = TRUE
WHERE chat_id = sqlc.arg(chat_id)
  AND user_id = sqlc.arg(user_id);

-- name: DeactivateUserChats :exec
UPDATE chats
SET is_active = FALSE
WHERE user_id = sqlc.arg(user_id);

-- name: ListActiveRecipientsWithTokens :many
SELECT 
    c.user_id,
    pt.expo_push_token
FROM chats c
LEFT JOIN user_push_tokens pt ON pt.user_id = c.user_id
WHERE c.chat_id = sqlc.arg(chat_id)
  AND c.user_id != sqlc.arg(sender_id)
  AND c.is_active = TRUE;
