package commands

import "testing"

func TestValidateCommand(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantOK  bool
		wantCmd string
	}{
		{
			name:    "end_call valid",
			raw:     `{"command_type":"end_call"}`,
			wantOK:  true,
			wantCmd: "end_call",
		},
		{
			name:    "enable_human_takeover valid",
			raw:     `{"command_type":"enable_human_takeover"}`,
			wantOK:  true,
			wantCmd: "enable_human_takeover",
		},
		{
			name:    "disable_human_takeover valid",
			raw:     `{"command_type":"disable_human_takeover"}`,
			wantOK:  true,
			wantCmd: "disable_human_takeover",
		},
		{
			name:    "transfer_to_number valid",
			raw:     `{"command_type":"transfer_to_number","parameters":{"phone_number":"+55 11 99999-0000"}}`,
			wantOK:  true,
			wantCmd: "transfer_to_number",
		},
		{
			name:   "transfer_to_number invalid phone",
			raw:    `{"command_type":"transfer_to_number","parameters":{"phone_number":"abc"}}`,
			wantOK: false,
		},
		{
			name:    "contextual_update valid",
			raw:     `{"command_type":"contextual_update","parameters":{"contextual_update":"Oferecer desconto de 15%"}}`,
			wantOK:  true,
			wantCmd: "contextual_update",
		},
		{
			name:   "contextual_update empty",
			raw:    `{"command_type":"contextual_update","parameters":{"contextual_update":"   "}}`,
			wantOK: false,
		},
		{
			name:    "send_human_message valid",
			raw:     `{"command_type":"send_human_message","parameters":{"text":"Olá, assumi seu atendimento."}}`,
			wantOK:  true,
			wantCmd: "send_human_message",
		},
		{
			name:   "send_human_message missing text",
			raw:    `{"command_type":"send_human_message"}`,
			wantOK: false,
		},
		{
			name:   "disallowed command",
			raw:    `{"command_type":"delete_agent"}`,
			wantOK: false,
		},
		{
			name:   "invalid json",
			raw:    `not-json`,
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd, err := Validate([]byte(tc.raw))
			if tc.wantOK {
				if err != nil {
					t.Fatalf("expected ok, got error: %v", err)
				}
				if string(cmd.CommandType) != tc.wantCmd {
					t.Fatalf("expected command_type %q, got %q", tc.wantCmd, cmd.CommandType)
				}
			} else if err == nil {
				t.Fatalf("expected error, got nil (cmd=%+v)", cmd)
			}
		})
	}
}
