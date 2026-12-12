// Copyright 2025-2026 Nuvolaris Inc
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published
// by the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package main

// Milvus browser tools (spec/23-browsers.md), over the Milvus RESTful API v2
// (/v2/vectordb/..., served on the same port as gRPC since Milvus 2.4). Plain
// net/http: no gRPC SDK, so the build stays CGO-free.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const (
	browseMilvusLimit      = 100
	browseMilvusCollMax    = 100
	browseMilvusVectorShow = 8
	browseMilvusReplyMax   = 8 << 20
)

// browseMilvusURLOverride lets tests point the client at an httptest server.
var browseMilvusURLOverride string

func milvusBase(cfg *opsConfig) (string, error) {
	if browseMilvusURLOverride != "" {
		return browseMilvusURLOverride, nil
	}
	if cfg.Milvus.Host == "" {
		return "", errors.New("Milvus is not enabled for this app")
	}
	port := cfg.Milvus.Port
	if port == 0 {
		port = 19530
	}
	return "http://" + cfg.Milvus.Host + ":" + strconv.Itoa(port), nil
}

// milvusPost calls one v2 endpoint with the app's database and token, and
// returns its "data" field.
func milvusPost(ctx context.Context, cfg *opsConfig, endpoint string, body map[string]any) (any, error) {
	base, err := milvusBase(cfg)
	if err != nil {
		return nil, err
	}
	if body == nil {
		body = map[string]any{}
	}
	if cfg.Milvus.DB.Name != "" {
		body["dbName"] = cfg.Milvus.DB.Name
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v2/vectordb/"+endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Milvus.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Milvus.Token)
	}
	resp, err := browseHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, browseMilvusReplyMax))
	if err != nil {
		return nil, err
	}
	var out struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("Milvus %s (the REST API needs Milvus 2.4 or later)", resp.Status)
		}
		return nil, fmt.Errorf("unreadable Milvus reply: %w", err)
	}
	if out.Code != 0 {
		return nil, fmt.Errorf("Milvus error %d: %s", out.Code, out.Message)
	}
	var v any
	if len(out.Data) > 0 {
		dec := json.NewDecoder(bytes.NewReader(out.Data))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
	}
	return v, nil
}

// shortenVectors cuts long numeric arrays (embeddings) to a few values, so a
// page of entities stays readable and small.
func shortenVectors(v any) any {
	switch t := v.(type) {
	case []any:
		if len(t) > browseMilvusVectorShow {
			numeric := true
			for _, x := range t {
				if _, ok := x.(json.Number); !ok {
					numeric = false
					break
				}
			}
			if numeric {
				head := append([]any(nil), t[:browseMilvusVectorShow]...)
				return map[string]any{"vector": head, "dim": len(t)}
			}
		}
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = shortenVectors(x)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = shortenVectors(x)
		}
		return out
	}
	return v
}

type milvusCollectionArgs struct {
	Collection string `json:"collection" jsonschema:"collection name"`
}

type milvusQueryArgs struct {
	Collection   string   `json:"collection" jsonschema:"collection name"`
	Filter       string   `json:"filter,omitempty" jsonschema:"boolean filter expression, e.g. id > 0"`
	OutputFields []string `json:"output_fields,omitempty" jsonschema:"fields to return; default all (*)"`
	Limit        int      `json:"limit,omitempty" jsonschema:"rows, at most 100"`
	Offset       int      `json:"offset,omitempty" jsonschema:"rows to skip"`
}

type milvusDeleteArgs struct {
	Collection string `json:"collection" jsonschema:"collection name"`
	Filter     string `json:"filter" jsonschema:"boolean filter expression selecting the entities to delete"`
}

func validMilvusName(name string) error {
	if name == "" {
		return errors.New("a collection is required")
	}
	if len(name) > 255 || strings.ContainsAny(name, " \t\r\n\"'") {
		return fmt.Errorf("invalid collection name %q", name)
	}
	return nil
}

func milvusCollections(ctx context.Context, cfg *opsConfig, _ mcpNoArgs) (map[string]any, error) {
	v, err := milvusPost(ctx, cfg, "collections/list", nil)
	if err != nil {
		return nil, err
	}
	names, _ := v.([]any)
	list := make([]map[string]any, 0, len(names))
	for i, n := range names {
		name, _ := n.(string)
		entry := map[string]any{"name": name}
		if i < browseMilvusCollMax {
			if st, err := milvusPost(ctx, cfg, "collections/get_stats", map[string]any{"collectionName": name}); err == nil {
				if m, ok := st.(map[string]any); ok {
					entry["rows"] = m["rowCount"]
				}
			}
			if ls, err := milvusPost(ctx, cfg, "collections/get_load_state", map[string]any{"collectionName": name}); err == nil {
				if m, ok := ls.(map[string]any); ok {
					entry["load_state"] = m["loadState"]
				}
			}
		}
		list = append(list, entry)
	}
	return map[string]any{"database": cfg.Milvus.DB.Name, "collections": list}, nil
}

func milvusDescribe(ctx context.Context, cfg *opsConfig, a milvusCollectionArgs) (map[string]any, error) {
	if err := validMilvusName(a.Collection); err != nil {
		return nil, err
	}
	v, err := milvusPost(ctx, cfg, "collections/describe", map[string]any{"collectionName": a.Collection})
	if err != nil {
		return nil, err
	}
	return map[string]any{"collection": a.Collection, "describe": v}, nil
}

func milvusQuery(ctx context.Context, cfg *opsConfig, a milvusQueryArgs) (map[string]any, error) {
	if err := validMilvusName(a.Collection); err != nil {
		return nil, err
	}
	limit := a.Limit
	if limit <= 0 || limit > browseMilvusLimit {
		limit = browseMilvusLimit
	}
	offset := a.Offset
	if offset < 0 {
		offset = 0
	}
	fields := a.OutputFields
	if len(fields) == 0 {
		fields = []string{"*"}
	}
	body := map[string]any{"collectionName": a.Collection, "filter": a.Filter, "outputFields": fields, "limit": limit, "offset": offset}
	v, err := milvusPost(ctx, cfg, "entities/query", body)
	if err != nil {
		return nil, err
	}
	rows, _ := shortenVectors(v).([]any)
	if rows == nil {
		rows = []any{}
	}
	return map[string]any{"collection": a.Collection, "filter": a.Filter, "limit": limit, "offset": offset, "rows": rows}, nil
}

func milvusDelete(ctx context.Context, cfg *opsConfig, a milvusDeleteArgs) (map[string]any, error) {
	if err := validMilvusName(a.Collection); err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Filter) == "" {
		return nil, errors.New("a filter is required to delete entities")
	}
	v, err := milvusPost(ctx, cfg, "entities/delete", map[string]any{"collectionName": a.Collection, "filter": a.Filter})
	if err != nil {
		return nil, err
	}
	return map[string]any{"collection": a.Collection, "filter": a.Filter, "result": v}, nil
}

func registerBrowseMilvusTools() {
	defineBrowseTool("milvus_collections", "List the app's Milvus collections with row counts and load state (for the Milvus browser).", milvusCollections)
	defineBrowseTool("milvus_describe", "Describe one Milvus collection of the app: fields, indexes, properties.", milvusDescribe)
	defineBrowseTool("milvus_query", "Query entities of one Milvus collection of the app with a filter (100 rows max; vectors shortened).", milvusQuery)
	defineBrowseTool("milvus_delete", "Delete the entities of one Milvus collection of the app that match a filter.", milvusDelete)
}
