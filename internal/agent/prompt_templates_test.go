package agent

import (
	"encoding/json"
	"testing"
)

func TestPromptTemplateReferenceFailsClosed(t *testing.T) {
	var p Profile
	if err := json.Unmarshal([]byte(`{"prompt_template":null}`), &p); err == nil {
		t.Fatal("null silently cleared the reference")
	}
	for _, id := range []PromptTemplateID{"Upper", "1", "a.B", "template/child", "a\n", "é"} {
		if (Profile{PromptTemplate: id}).Validate() == nil {
			t.Fatal("invalid reference", id)
		}
	}
	p = Profile{PromptTemplate: "valid_123", Prompt: "local only"}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.prepare(codingPrompt, proposalBytes, 8192); err == nil {
		t.Fatal("unresolved template sent to adapter")
	}
}
