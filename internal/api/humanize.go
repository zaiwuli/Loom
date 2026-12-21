package api

import (
	"errors"
	"strings"

	"github.com/zaiwuli/Loom/internal/p115"
)

// humanizeError is the single display-layer entry point for backend errors:
// task details, API "error" fields, Telegram failure reasons and logs that
// end up on screen. It keeps the original code/text as a bracket supplement.
// Internal error values / JSON contracts are unchanged.
func humanizeError(err error) string {
	if err == nil {
		return ""
	}
	var ce *cloudExtractError
	if errors.As(err, &ce) {
		if ce.ExtractStatus == "password" {
			return "压缩包需要密码或密码错误（已尝试密码本中的密码）"
		}
		if ce.Cause != nil {
			if idx := strings.Index(ce.Message, ce.Cause.Error()); idx >= 0 {
				if prefix := strings.TrimSpace(ce.Message[:idx]); prefix != "" {
					return prefix + humanizeError(ce.Cause)
				}
				return humanizeError(ce.Cause)
			}
		}
		return humanizeErrorText(ce.Message)
	}
	return p115.HumanizeError(err)
}

// humanizeErrorText is humanizeError for already-stringified details.
func humanizeErrorText(s string) string {
	return p115.HumanizeText(s)
}
