package agent

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"forgepilot/internal/jsoncheck"
)

// Permit provider metadata, but reject duplicate keys, noncanonical aliases
// of the fields that control model selection, invalid UTF-8 and broken escapes.
var catalogSchema = jsoncheck.New("catalog", jsoncheck.Records{
	"catalog": {
		"data": "[]model", "models": "[]model", "error": "", "errors": "",
		"object": "", "type": "", "success": "",
		"has_more": "", "last_id": "", "nextPageToken": "", "next_page_token": "",
		"next": "", "next_cursor": "", "next_page": "", "hasMore": "", "links": "links",
		"nextCursor": "", "nextPage": "", "pagination": "", "pageInfo": "", "has_next_page": "", "hasNextPage": "",
		"total": "", "total_count": "", "totalCount": "",
	},
	"links": {"next": ""},
	"model": {"id": "", "name": "", "error": "", "errors": "", "type": "", "object": "", "supportedGenerationMethods": "", "max_output_tokens": ""},
})

type catalogPage struct {
	ids      []string
	limits   map[string]int
	next     string
	limited  bool
	overflow bool
}

func catalogError(s string) bool { return strings.EqualFold(strings.TrimSpace(s), "error") }

// Only native protocol cursors are sent, never a next URL supplied by the
// response. A compatible gateway may signal more data by other means. In
// that case we keep positive matches, but cannot draw negative conclusions.
func decodeCatalogPage(protocol string, b []byte) (catalogPage, bool) {
	var doc struct {
		Data          json.RawMessage `json:"data"`
		Models        json.RawMessage `json:"models"`
		Error         json.RawMessage `json:"error"`
		Errors        json.RawMessage `json:"errors"`
		Type          string          `json:"type"`
		Object        string          `json:"object"`
		Success       json.RawMessage `json:"success"`
		More          json.RawMessage `json:"has_more"`
		Last          json.RawMessage `json:"last_id"`
		Token         json.RawMessage `json:"nextPageToken"`
		Next          json.RawMessage `json:"next"`
		NextCursor    json.RawMessage `json:"next_cursor"`
		NextPage      json.RawMessage `json:"next_page"`
		NextPageToken json.RawMessage `json:"next_page_token"`
		HasMore       json.RawMessage `json:"hasMore"`
		Cursor        json.RawMessage `json:"nextCursor"`
		Page          json.RawMessage `json:"nextPage"`
		Pagination    json.RawMessage `json:"pagination"`
		PageInfo      json.RawMessage `json:"pageInfo"`
		HasNext       json.RawMessage `json:"has_next_page"`
		HasNextPage   json.RawMessage `json:"hasNextPage"`
		Total         *int            `json:"total"`
		TotalCount    *int            `json:"total_count"`
		Count         *int            `json:"totalCount"`
		Links         struct {
			Next json.RawMessage `json:"next"`
		} `json:"links"`
	}
	var page catalogPage
	if !catalogSchema.Object(b, 32) || json.Unmarshal(b, &doc) != nil || doc.Error != nil || doc.Errors != nil ||
		catalogError(doc.Type) || catalogError(doc.Object) || doc.Success != nil && !bytes.Equal(doc.Success, []byte("true")) {
		return page, false
	}
	raw := doc.Data
	if protocol == "gemini" {
		if doc.Data != nil {
			return page, false
		}
		raw = doc.Models
	} else if doc.Models != nil {
		return page, false
	}
	if len(raw) == 0 || raw[0] != '[' {
		return page, false
	}

	var more bool
	if doc.More != nil && (bytes.Equal(doc.More, []byte("null")) || json.Unmarshal(doc.More, &more) != nil) {
		return page, false
	}
	if protocol == "anthropic" && more {
		if json.Unmarshal(doc.Last, &page.next) != nil || page.next == "" {
			return page, false
		}
	} else if more || doc.More == nil && doc.Last != nil {
		page.limited = true
	}
	if doc.Token != nil {
		var token *string
		if json.Unmarshal(doc.Token, &token) != nil || token == nil || *token == "" {
			return page, false
		}
		if protocol == "gemini" {
			page.next = *token
		} else {
			page.limited = true
		}
	}
	for _, v := range []json.RawMessage{doc.Next, doc.NextPage, doc.NextCursor, doc.NextPageToken, doc.HasMore, doc.Links.Next,
		doc.Page, doc.Cursor, doc.Pagination, doc.PageInfo, doc.HasNext, doc.HasNextPage} {
		if len(v) > 0 && !bytes.Equal(v, []byte("null")) && !bytes.Equal(v, []byte("false")) && !bytes.Equal(v, []byte(`""`)) {
			page.limited = true
		}
	}

	// Stream individual rows to avoid allocating a struct for every entry
	// in a two-MiB array of tiny objects. The entire JSON was checked above.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return page, false
	}
	rows := 0
	for decoder.More() {
		rows++
		var item struct {
			ID      *string         `json:"id"`
			Name    *string         `json:"name"`
			Error   json.RawMessage `json:"error"`
			Errors  json.RawMessage `json:"errors"`
			Type    string          `json:"type"`
			Object  string          `json:"object"`
			Methods json.RawMessage `json:"supportedGenerationMethods"`
			Limit   json.RawMessage `json:"max_output_tokens"`
		}
		if decoder.Decode(&item) != nil || item.Error != nil || item.Errors != nil || catalogError(item.Type) || catalogError(item.Object) {
			return page, false
		}
		id := item.ID
		if protocol == "gemini" {
			id = item.Name
		}
		if id == nil {
			return page, false
		}
		if protocol == ProtocolAgentSDK {
			var limit int
			if item.Limit != nil && (json.Unmarshal(item.Limit, &limit) != nil || limit < 1 || limit > 65536) {
				return page, false
			}
			// Keep absence distinct from a conflicting duplicate, including a
			// second row beyond the retained prefix of a limited catalog.
			if page.limits == nil {
				page.limits = make(map[string]int)
			}
			if prev, ok := page.limits[*id]; ok && prev != limit {
				return page, false
			}
			if rows <= catalogIDLimit {
				page.limits[*id] = limit
			}
		}
		if protocol == "gemini" && item.Methods != nil {
			var methods []string
			if json.Unmarshal(item.Methods, &methods) != nil || methods == nil {
				return page, false
			}
			for _, method := range methods {
				if method == "" || !validName(method) {
					return page, false
				}
			}
			if !slices.Contains(methods, "generateContent") {
				continue
			}
		}
		// Validate even rows beyond the retained prefix: an explicit error
		// mixed into the tail invalidates the complete document.
		if rows > catalogIDLimit {
			page.overflow = true
			continue
		}
		model := ModelID(protocol, *id)
		if protocol == "gemini" && !geminiID.MatchString(model) {
			page.limited = true
			continue
		}
		page.ids = append(page.ids, model)
	}
	for _, count := range []*int{doc.Total, doc.TotalCount, doc.Count} {
		if count != nil && *count != rows {
			page.limited = true
		}
	}
	return page, true
}
