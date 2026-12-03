package unifyport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIncomingCallLiteralFieldsRemainTyped(t *testing.T) {
	var event CallIncomingWebhookEvent
	if err := json.Unmarshal([]byte(`{"data":{"call":{"id":"call_example","direction":"inbound","media_type":"voice","state":"ringing"},"sender":{"id":"peer_example"},"join_url":"https://calls.example.com/example"}}`), &event); err != nil {
		t.Fatal(err)
	}
	// const 不能退化为 interface{}；使用生成枚举才能识别不属于该声明的方向或状态。
	if !event.Data.Call.Direction.Valid() || !event.Data.Call.State.Valid() {
		t.Fatal("incoming call literals were lost")
	}
	event.Data.Call.Direction = "outbound"
	if event.Data.Call.Direction.Valid() {
		t.Fatal("incoming-call direction was widened")
	}
}

func TestDeleteAccountPreservesAcceptedOperation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodDelete || request.URL.Path != "/v1/accounts/acc_example" {
			t.Errorf("wrong delete request")
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(writer, `{"data":{"operation_id":"op_example","kind":"DELETE","state":"PENDING"}}`)
	}))
	defer server.Close()
	client, err := NewClient(Config{BaseURL: server.URL, APIKeyProvider: StaticAPIKey("test-key"), HTTPClient: server.Client(), AllowInsecureHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.DeleteAccount(context.Background(), DeleteAccountInput{AccountID: "acc_example"})
	// 202 仅表示接收操作；必须保留操作 ID 和状态，不能转换为 NoContent 或成功完成。
	if err != nil || result.StatusCode != 202 || result.Data == nil || result.Data.OperationID != "op_example" || result.Data.State != "PENDING" {
		t.Fatalf("accepted deletion: %#v %v", result, err)
	}
}

func TestIdempotentAccountCreationDoesNotEnableAutomaticRetry(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		attempts.Add(1)
		if request.Header.Get("Idempotency-Key") != "idem_example" || request.Header.Get("X-Api-Key") != "test-key" {
			t.Error("creation headers were not preserved")
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(503)
		_, _ = io.WriteString(writer, `{"error":{"code":"wallet_unavailable","numeric_code":"20028"}}`)
	}))
	defer server.Close()
	client, err := NewClient(Config{BaseURL: server.URL, APIKeyProvider: StaticAPIKey("test-key"), HTTPClient: server.Client(), AllowInsecureHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	key := "idem_example"
	_, err = client.CreateAccount(context.Background(), CreateAccountInput{Params: &CreateAccountParams{IdempotencyKey: &key}, Body: CreateAccountRequestBody{Provider: "whatsapp", Region: "example", AuthMode: "qrcode"}})
	var apiError *APIError
	if !errors.As(err, &apiError) || apiError.NumericCode != "20028" || attempts.Load() != 1 {
		t.Fatalf("creation retry policy: %#v attempts=%d", err, attempts.Load())
	}
}

func TestProfileResponseAndOptionalAuthRequest(t *testing.T) {
	for _, tc := range []struct {
		status int
		json   string
	}{
		{200, `{"data":{"status":"sent"}}`},
		{207, `{"data":{"display_name":"rejected","avatar_url":"confirmed"}}`},
	} {
		response := &http.Response{StatusCode: tc.status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(tc.json))}
		result, err := parseUpdateAccountProfileResponse(response)
		if err != nil {
			t.Fatal(err)
		}
		if tc.status == 207 {
			if result.Data.Status200 != nil || result.Data.Status207 == nil || result.Data.Status207.AvatarURL != "confirmed" || result.Data.Status207.DisplayName != "rejected" {
				t.Fatal("partial result lost")
			}
		} else if result.Data.Status200 == nil || result.Data.Status207 != nil {
			t.Fatal("missing successful profile result")
		}
	}
	var authRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		want := ""
		if authRequests.Add(1) == 2 {
			want = `{"redirect_url":"https://example.com/done"}`
		}
		if string(data) != want {
			t.Errorf("unexpected auth body %s", data)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{"data":{}}`)
	}))
	defer server.Close()
	client, err := NewClient(Config{BaseURL: server.URL, APIKeyProvider: StaticAPIKey("test-key"), AllowInsecureHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	redirect := "https://example.com/done"
	for _, body := range []*CreateAccountAuthSessionRequestBody{nil, {RedirectURL: &redirect}} {
		if _, err := client.CreateAccountAuthSession(context.Background(), CreateAccountAuthSessionInput{AccountID: "acc_example", Body: body}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConversationHistoryAnchorCompatibility(t *testing.T) {
	// 原调用方继续直接构造 WhatsApp 锚点，TikTok 游标不能与消息位置混发。
	cursor := "earlier"
	for _, body := range []ConversationHistoryRequest{
		{ConversationID: "chat", Before: ConversationHistoryBefore{MessageID: "msg", Direction: "inbound", SentAt: time.Unix(1, 0).UTC()}},
		{ConversationID: "chat", BeforeCursor: &cursor},
	} {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		var decoded ConversationHistoryRequest
		if err := json.Unmarshal(raw, &decoded); err != nil || !reflect.DeepEqual(body, decoded) {
			t.Fatalf("history round trip: %s %v", raw, err)
		}
	}
	both := ConversationHistoryRequest{Before: ConversationHistoryBefore{MessageID: "msg"}, BeforeCursor: &cursor}
	if _, err := both.wireBody(); err == nil {
		t.Fatal("accepted ambiguous anchor")
	}
}
