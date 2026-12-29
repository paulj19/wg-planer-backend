package chat

import (
	"testing"

	"github.com/google/uuid"
)

func ptrUint64(v uint64) *uint64 { return &v }
func ptrStr(v string) *string    { return &v }

func TestValidateSendMessageParams(t *testing.T) {
	validUUID := uuid.NewString()

	tests := []struct {
		name    string
		params  SendMessageParams
		wantErr error
	}{
		{
			name: "valid new DIRECT chat",
			params: SendMessageParams{
				SenderID:        1,
				ClientMessageID: validUUID,
				Content:         "Hallo",
				ChatType:        "DIRECT",
				ReceiverID:      ptrUint64(2),
			},
		},
		{
			name: "unauthorized sender",
			params: SendMessageParams{
				SenderID:        0,
				ClientMessageID: validUUID,
				Content:         "Hallo",
				ChatType:        "DIRECT",
				ReceiverID:      ptrUint64(2),
			},
			wantErr: ErrUnauthorized,
		},
		{
			name: "empty content",
			params: SendMessageParams{
				SenderID:        1,
				ClientMessageID: validUUID,
				Content:         "   ",
				ChatType:        "DIRECT",
				ReceiverID:      ptrUint64(2),
			},
			wantErr: ErrEmptyContent,
		},
		{
			name: "invalid uuid",
			params: SendMessageParams{
				SenderID:        1,
				ClientMessageID: "not-a-uuid",
				Content:         "Hallo",
				ChatType:        "DIRECT",
				ReceiverID:      ptrUint64(2),
			},
			wantErr: ErrInvalidClientID,
		},
		{
			name: "reject FLOOR lazy creation",
			params: SendMessageParams{
				SenderID:        1,
				ClientMessageID: validUUID,
				Content:         "Hallo",
				ChatType:        "FLOOR",
				ReceiverID:      ptrUint64(2),
			},
			wantErr: ErrGroupLazyCreate,
		},
		{
			name: "reject self as receiver",
			params: SendMessageParams{
				SenderID:        1,
				ClientMessageID: validUUID,
				Content:         "Hallo",
				ChatType:        "DIRECT",
				ReceiverID:      ptrUint64(1),
			},
			wantErr: ErrInvalidReceiver,
		},
		{
			name: "existing chat skips new-chat checks",
			params: SendMessageParams{
				SenderID:        1,
				ChatID:          ptrUint64(100),
				ClientMessageID: validUUID,
				Content:         "Hallo",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSendMessageParams(tc.params)
			if tc.wantErr != nil {
				if err != tc.wantErr {
					t.Fatalf("got err %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
		})
	}
}
