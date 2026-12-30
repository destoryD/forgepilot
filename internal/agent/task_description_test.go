package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestTaskDescriptionPreservedAcrossModelRequests(t *testing.T) {
	for name, body := range map[string]string{
		"chinese": strings.Repeat("验", 3992) + "\n不得重复扣款。",
		"unicode": strings.Repeat("🧪", 3998) + "结尾",
		"escaped": strings.Repeat("<", 3998) + "结束",
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			client := Client{BaseURL: "http://127.0.0.1/v1", Model: "local", HTTPClient: &http.Client{Transport: transport{func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Messages []struct{ Role, Content string }
				}
				var payload request
				if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Messages) != 2 || in.Messages[1].Role != "user" ||
					json.Unmarshal([]byte(in.Messages[1].Content), &payload) != nil || payload.Description != body {
					t.Errorf("call %d lost part of the description: %d of %d bytes", calls, len(payload.Description), len(body))
				}
				if calls >= 3 {
					t.Error("unexpected extra call")
					return
				}
				answer := []string{
					`{"advice":"verify payment"}`,
					`{"summary":"prevent retry","edits":[{"path":"src/pay.go","before":"old","after":"new"}]}`,
					`{"approved":true,"feedback":"checked"}`,
				}[calls]
				calls++
				fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`, answer)
			}}}}
			task := Task{Title: "付款", Description: body, Files: map[string]string{"src/pay.go": "old"}}
			plan, err := client.Plan(t.Context(), task)
			if err != nil {
				t.Fatal(err)
			}
			task.Advice = plan.Advice
			p, err := client.Propose(t.Context(), task)
			if err != nil {
				t.Fatal(err)
			}
			review, err := client.Review(t.Context(), task, p)
			if err != nil || !review.Approved || calls != 3 {
				t.Fatal("incomplete end-to-end context", err)
			}
			client.Options.ContextKiB = 8
			if _, err := client.Plan(t.Context(), task); err == nil {
				t.Error("accepted partial planning input")
			}
			if _, err := client.Propose(t.Context(), task); err == nil {
				t.Error("accepted partial coding input")
			}
			if _, err := client.Review(t.Context(), task, p); err == nil {
				t.Error("accepted partial review input")
			}
			if calls != 3 {
				t.Fatal("made another request outside the context budget")
			}
		})
	}
}

func TestTaskDescriptionReviewEnvelope(t *testing.T) {
	profile := Profile{ContextKiB: 8}
	spec, err := profile.taskSpec("review")
	if err != nil {
		t.Fatal(err)
	}
	task := Task{Title: "检查", Description: strings.Repeat("验", 2150)}
	patch := Proposal{Changes: map[string]string{"a": "b"}}
	req, err := reviewInput(task, patch, spec.userBytes)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(req)
	task.Description += strings.Repeat("x", spec.userBytes-len(data))
	if len([]rune(task.Description)) > 4000 {
		t.Fatal("invalid fixture")
	}
	for _, p := range []*Proposal{nil, &patch} {
		if err := profile.CheckTaskContext("review", task, p); err != nil {
			t.Fatal("rejected exact boundary", err)
		}
	}
	task.Description += "x"
	for _, p := range []*Proposal{nil, &patch} {
		if err := profile.CheckTaskContext("review", task, p); err != ErrTaskContext {
			t.Fatal("accepted content without room for any change", err)
		}
	}
}
