-- +goose Up
CREATE TABLE IF NOT EXISTS chat_sequences (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS chats (
    chat_id              BIGINT UNSIGNED NOT NULL,
    user_id              BIGINT UNSIGNED NOT NULL,

    chat_type            ENUM('DIRECT', 'DIRECT_ADMIN', 'FLOOR', 'ADMIN_GROUP') NOT NULL DEFAULT 'DIRECT',
    group_id             VARCHAR(100)    NULL,
    direct_pair_key      VARCHAR(64)     NULL,

    display_name         VARCHAR(255)    NOT NULL,
    role_label           VARCHAR(100)    NULL,
    is_active            BOOLEAN         NOT NULL DEFAULT TRUE,

    last_read_message_id BIGINT UNSIGNED NULL     DEFAULT NULL,
    is_deleted           BOOLEAN         NOT NULL DEFAULT FALSE,

    created_at           DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at           DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),

    PRIMARY KEY (chat_id, user_id),
    UNIQUE KEY uq_chats_direct_pair (direct_pair_key, user_id),
    INDEX idx_chats_user_inbox (user_id, is_deleted, updated_at DESC),
    INDEX idx_chats_group_lookup (chat_type, group_id),

    CONSTRAINT fk_chats_sequence
        FOREIGN KEY (chat_id) REFERENCES chat_sequences (id)
        ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS messages (
    id                BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    chat_id           BIGINT UNSIGNED NOT NULL,
    sender_id         BIGINT UNSIGNED NOT NULL,

    content           TEXT            NOT NULL,
    is_edited         BOOLEAN         NOT NULL DEFAULT FALSE,
    client_message_id CHAR(36)        NOT NULL,

    is_deleted_all    BOOLEAN         NOT NULL DEFAULT FALSE,

    created_at        DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at        DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),

    PRIMARY KEY (id),
    UNIQUE KEY uq_messages_client_msg_id (client_message_id),
    INDEX idx_messages_chat_cursor (chat_id, id DESC),

    CONSTRAINT fk_messages_sequence
        FOREIGN KEY (chat_id) REFERENCES chat_sequences (id)
        ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS deleted_messages (
    message_id BIGINT UNSIGNED NOT NULL,
    user_id    BIGINT UNSIGNED NOT NULL,
    deleted_at DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),

    PRIMARY KEY (message_id, user_id),
    INDEX idx_deleted_messages_user (user_id, message_id),

    CONSTRAINT fk_deleted_messages_msg
        FOREIGN KEY (message_id) REFERENCES messages (id)
        ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS admins (
    user_id      BIGINT UNSIGNED NOT NULL,
    display_name VARCHAR(255)    NOT NULL,

    roles        JSON            NOT NULL,
    group_ids    JSON            NULL,

    is_active    BOOLEAN         NOT NULL DEFAULT TRUE,
    created_at   DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at   DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),

    PRIMARY KEY (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS user_push_tokens (
    user_id         BIGINT UNSIGNED NOT NULL,
    expo_push_token VARCHAR(255)    NOT NULL,
    updated_at      DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),

    PRIMARY KEY (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE IF EXISTS user_push_tokens;
DROP TABLE IF EXISTS deleted_messages;
DROP TABLE IF EXISTS messages;
DROP TABLE IF EXISTS chats;
DROP TABLE IF EXISTS admins;
DROP TABLE IF EXISTS chat_sequences;
