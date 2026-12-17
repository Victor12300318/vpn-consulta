package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"consultar-cpf/internal/types"
)

var phoneRegex = regexp.MustCompile(`^\+?[0-9 ()-]{6,20}$`)

var allowedSet = func() map[types.CommandType]bool {
	m := make(map[types.CommandType]bool, len(types.AllowedCommands))
	for _, c := range types.AllowedCommands {
		m[c] = true
	}
	return m
}()

func Validate(raw []byte) (types.ControlCommand, error) {
	var parsed types.ControlCommand
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return types.ControlCommand{}, errors.New("Command must be a valid JSON object.")
	}

	if !allowedSet[parsed.CommandType] {
		return types.ControlCommand{}, fmt.Errorf("Unknown or disallowed command_type: %q", parsed.CommandType)
	}

	switch parsed.CommandType {
	case types.CmdTransferToNumber:
		phone, _ := parsed.Parameters["phone_number"].(string)
		phone = strings.TrimSpace(phone)
		if !phoneRegex.MatchString(phone) {
			return types.ControlCommand{}, errors.New("transfer_to_number requires a valid 'phone_number'.")
		}
		return types.ControlCommand{
			CommandType: parsed.CommandType,
			Parameters:  map[string]any{"phone_number": phone},
		}, nil

	case types.CmdContextualUpdate:
		text, _ := parsed.Parameters["contextual_update"].(string)
		if strings.TrimSpace(text) == "" {
			return types.ControlCommand{}, errors.New("contextual_update requires non-empty 'contextual_update'.")
		}
		return types.ControlCommand{
			CommandType: parsed.CommandType,
			Parameters:  map[string]any{"contextual_update": text},
		}, nil

	case types.CmdSendHumanMessage:
		text, _ := parsed.Parameters["text"].(string)
		if strings.TrimSpace(text) == "" {
			return types.ControlCommand{}, errors.New("send_human_message requires non-empty 'text'.")
		}
		return types.ControlCommand{
			CommandType: parsed.CommandType,
			Parameters:  map[string]any{"text": text},
		}, nil

	case types.CmdEndCall, types.CmdEnableHumanTakeover, types.CmdDisableHumanTakeover:
		return types.ControlCommand{CommandType: parsed.CommandType}, nil

	default:
		return types.ControlCommand{}, errors.New("Unhandled command.")
	}
}
