package ui

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/axiom-studio/memora/pkg/types"
	"github.com/axiom-studio/memora/pkg/types/api"
)

// postEdgeLink submits the console Link Edge form to h and returns the
// response body.
func postEdgeLink(t *testing.T, h *Handler, ws, src, dst, edgeType string) string {
	t.Helper()
	form := url.Values{"workspace_id": {ws}, "source_memory_id": {src}, "target_memory_id": {dst}, "edge_type": {edgeType}}
	r := httptest.NewRequest("POST", "/ui/api/edges/link", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.handleEdgeLink(w, r)
	return w.Body.String()
}

// The console used to show the graph store's raw sentinels: a duplicate
// edge read "memora: already exists" (taken for "the memory exists"), and
// a federated peer's memory ID only "not found" (#8291).
func TestEdgeLink_ErrorsExplainDuplicateAndForeignMemory(t *testing.T) {
	ds, svc := realDataSource(t)
	ctx := context.Background()
	ws := &types.Workspace{Name: "edges"}
	if err := svc.Metadata.CreateWorkspace(ctx, ws); err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	a, err := ds.ImprintMemory(ctx, ws.ID, api.ImprintRequest{Content: "alpha"})
	if err != nil {
		t.Fatalf("ImprintMemory: %v", err)
	}
	b, err := ds.ImprintMemory(ctx, ws.ID, api.ImprintRequest{Content: "beta"})
	if err != nil {
		t.Fatalf("ImprintMemory: %v", err)
	}
	h := mustHandler(t)
	h.SetDataSource(ds)

	if body := postEdgeLink(t, h, ws.ID, a.ID, b.ID, "references"); !strings.Contains(body, "Edge Created") {
		t.Fatalf("first link: want Edge Created, got %s", body)
	}

	dup := postEdgeLink(t, h, ws.ID, a.ID, b.ID, "references")
	for _, want := range []string{"A references edge from " + a.ID + " to " + b.ID + " already exists", "unlink the existing edge"} {
		if !strings.Contains(dup, want) {
			t.Errorf("duplicate link: missing %q in %s", want, dup)
		}
	}
	if strings.Contains(dup, "memora: already exists") {
		t.Errorf("duplicate link still shows the raw sentinel: %s", dup)
	}

	peerMemory := types.NewID() // an ID this node does not hold, as from a federated peer
	foreign := postEdgeLink(t, h, ws.ID, a.ID, peerMemory, "references")
	for _, want := range []string{"Not found in this workspace on this node: target memory " + peerMemory, "federated peer cannot be linked"} {
		if !strings.Contains(foreign, want) {
			t.Errorf("foreign target: missing %q in %s", want, foreign)
		}
	}

	if body := postEdgeLink(t, h, ws.ID, a.ID, b.ID, "mentions"); !strings.Contains(body, "Edge Created") {
		t.Fatalf("same pair, other type: want Edge Created, got %s", body)
	}
}
