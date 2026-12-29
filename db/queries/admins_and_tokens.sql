-- name: ListActiveAdmins :many
SELECT
    user_id,
    display_name,
    roles,
    group_ids
FROM admins
WHERE is_active = TRUE
ORDER BY display_name ASC;

-- name: GetActiveAdminByUserID :one
SELECT
    user_id,
    display_name,
    roles,
    group_ids
FROM admins
WHERE user_id = sqlc.arg(user_id)
  AND is_active = TRUE;

-- name: DeactivateAdmin :exec
UPDATE admins
SET is_active = FALSE
WHERE user_id = sqlc.arg(user_id);

-- name: UpsertExpoPushToken :exec
INSERT INTO user_push_tokens (user_id, expo_push_token)
VALUES (sqlc.arg(user_id), sqlc.arg(expo_push_token))
ON DUPLICATE KEY UPDATE
    expo_push_token = VALUES(expo_push_token),
    updated_at = CURRENT_TIMESTAMP(6);

-- name: DeleteExpoPushToken :exec
DELETE FROM user_push_tokens
WHERE user_id = sqlc.arg(user_id);
