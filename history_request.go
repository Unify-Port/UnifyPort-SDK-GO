package unifyport

import (
	"encoding/json"
	"fmt"

	"github.com/Unify-Port/UnifyPort-SDK-GO/internal/wire"
)

// ConversationHistoryRequest 保留已有 WhatsApp 调用的 Before 字段；TikTok 游标使用同一线上字段的另一个分支。
type ConversationHistoryRequest struct {
	Before         ConversationHistoryBefore
	ConversationID string
	Limit          *int
	BeforeCursor   *string
}

type RequestConversationHistoryRequestBody = ConversationHistoryRequest

func (r ConversationHistoryRequest) wireBody() (wire.RequestConversationHistoryJSONRequestBody, error) {
	body := wire.ConversationHistoryRequest{ConversationID: r.ConversationID, Limit: r.Limit}
	if r.BeforeCursor == nil {
		err := body.Before.FromConversationHistoryBefore(r.Before)
		return body, err
	}
	if r.Before != (ConversationHistoryBefore{}) {
		return body, &ConfigurationError{Field: "BeforeCursor", Reason: "cannot be combined with a WhatsApp message anchor"}
	}
	err := body.Before.FromConversationHistoryRequestBefore1(wire.ConversationHistoryRequestBefore1{Cursor: *r.BeforeCursor})
	return body, err
}

func (r ConversationHistoryRequest) MarshalJSON() ([]byte, error) {
	body, err := r.wireBody()
	if err != nil {
		return nil, err
	}
	return json.Marshal(body)
}

func (r *ConversationHistoryRequest) UnmarshalJSON(data []byte) error {
	var body struct {
		Before         json.RawMessage `json:"before"`
		ConversationID string          `json:"conversation_id"`
		Limit          *int            `json:"limit"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body.Before, &fields); err != nil {
		return err
	}
	next := ConversationHistoryRequest{ConversationID: body.ConversationID, Limit: body.Limit}
	if raw, ok := fields["cursor"]; ok {
		if len(fields) != 1 {
			return fmt.Errorf("cursor cannot be combined with message anchor fields")
		}
		if err := json.Unmarshal(raw, &next.BeforeCursor); err != nil {
			return err
		}
		if next.BeforeCursor == nil {
			return fmt.Errorf("cursor must be a string")
		}
	} else if err := json.Unmarshal(body.Before, &next.Before); err != nil {
		return err
	}
	*r = next
	return nil
}
