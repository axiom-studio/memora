package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/axiom-studio/memora/pkg/adapter"
	"github.com/axiom-studio/memora/pkg/types"
	"github.com/axiom-studio/memora/pkg/types/api"
)

type ServiceDataSource struct {
	Metadata    adapter.MetadataStore
	Vector      adapter.VectorStore
	Ledger      adapter.LedgerStore
	Content     adapter.ContentStore
	Graph       adapter.GraphStore
	RecallFunc  func(ctx context.Context, wsID string, req api.RecallRequest) (*api.RecallResponse, error)
	ImprintFunc func(ctx context.Context, wsID, agentID string, req api.ImprintRequest) (*api.ImprintResponse, error)
	UpdateFunc  func(ctx context.Context, wsID, memID, agentID, ifMatch string, req api.UpdateRequest) (*api.UpdateResponse, error)
	PatchFunc   func(ctx context.Context, wsID, memID, agentID, ifMatch string, req api.PatchRequest) (*api.PatchResponse, error)
	AppendFunc  func(ctx context.Context, wsID, memID, agentID, ifMatch string, req api.AppendRequest) (*api.AppendResponse, error)
	ForgetFunc  func(ctx context.Context, wsID, memID, agentID string) (*api.ForgetResponse, error)
	// RegisterAgentFunc and DeactivateAgentFunc register and deactivate
	// agents with a ledger entry (Service.RegisterAgent and
	// DeactivateAgent); nil falls back to the metadata store.
	RegisterAgentFunc   func(ctx context.Context, a *types.Agent, byAgent string) error
	DeactivateAgentFunc func(ctx context.Context, wsID, agentID, byAgent string) error
	// LinkFunc, CreatePinFunc and DeletePinFunc go through the service,
	// which ledgers them (#6171); nil falls back to the stores.
	LinkFunc      func(ctx context.Context, e types.Edge) (types.Edge, error)
	CreatePinFunc func(ctx context.Context, p *types.Pin) error
	DeletePinFunc func(ctx context.Context, wsID, pinID, byAgent string) error
	// UnlinkFunc removes an edge as an agent (Service.GraphUnlink).
	UnlinkFunc      func(ctx context.Context, wsID, edgeID, agentID string) error
	EmbedQueueDepth func() int
}

func (s *ServiceDataSource) DashboardStats(ctx context.Context) (DashboardStats, error) {
	stats := DashboardStats{}

	ws, _, err := s.Metadata.ListWorkspaces(ctx, "", 1000)
	if err != nil {
		return stats, err
	}
	stats.WorkspaceCount = len(ws)

	var totalMem, readyMem int
	for _, w := range ws {
		mems, _, err := s.Metadata.ListMemories(ctx, w.ID, "", "", 10000)
		if err != nil {
			continue
		}
		totalMem += len(mems)
		for _, m := range mems {
			if m.RecallReady {
				readyMem++
			}
		}
	}
	stats.MemoryCount = totalMem
	if totalMem > 0 {
		stats.RecallReadyPct = (readyMem * 100) / totalMem
	}

	if s.EmbedQueueDepth != nil {
		stats.EmbedQueueDepth = s.EmbedQueueDepth()
	}

	return stats, nil
}

func (s *ServiceDataSource) RecentLedgerEntries(ctx context.Context, limit int) ([]api.LedgerEntry, error) {
	if s.Ledger == nil || !s.Ledger.Capabilities().SupportsQuery {
		return nil, nil
	}
	entries, _, err := s.Ledger.Query(ctx, adapter.LedgerQuery{Limit: limit})
	return entries, err
}

func (s *ServiceDataSource) LedgerEntriesSince(ctx context.Context, since time.Time, ops []string, limit int) ([]api.LedgerEntry, error) {
	if s.Ledger == nil || !s.Ledger.Capabilities().SupportsQuery {
		return nil, nil
	}
	entries, _, err := s.Ledger.Query(ctx, adapter.LedgerQuery{
		Since: &since,
		Op:    ops,
		Limit: limit,
	})
	return entries, err
}

func (s *ServiceDataSource) ListWorkspaces(ctx context.Context) ([]WorkspaceSummary, error) {
	ws, _, err := s.Metadata.ListWorkspaces(ctx, "", 1000)
	if err != nil {
		return nil, err
	}
	out := make([]WorkspaceSummary, len(ws))
	for i, w := range ws {
		agents, _ := s.Metadata.ListAgents(ctx, w.ID, 0)
		mems, _, _ := s.Metadata.ListMemories(ctx, w.ID, "", "", 10000)
		out[i] = WorkspaceSummary{
			ID:             w.ID,
			Name:           w.Name,
			EmbeddingModel: w.EmbeddingModel,
			AgentCount:     len(agents),
			MemoryCount:    len(mems),
			CreatedAt:      w.CreatedAt,
		}
	}
	return out, nil
}

func (s *ServiceDataSource) GetWorkspace(ctx context.Context, id string) (*WorkspaceDetail, error) {
	w, err := s.Metadata.GetWorkspace(ctx, id)
	if err != nil {
		return nil, err
	}
	agents, _ := s.Metadata.ListAgents(ctx, w.ID, 0)
	mems, _, _ := s.Metadata.ListMemories(ctx, w.ID, "", "", 10000)
	return &WorkspaceDetail{
		WorkspaceSummary: WorkspaceSummary{
			ID:             w.ID,
			Name:           w.Name,
			EmbeddingModel: w.EmbeddingModel,
			AgentCount:     len(agents),
			MemoryCount:    len(mems),
			CreatedAt:      w.CreatedAt,
		},
		Region:                    w.Region,
		ChunkerID:                 w.ChunkerID,
		AutoLinkEnabled:           w.AutoLinkEnabled,
		AutoLinkThreshold:         w.AutoLinkThreshold,
		AutoLinkMaxEdges:          w.AutoLinkMaxEdges,
		AutoLinkMaxIncomingPerDay: w.AutoLinkMaxIncomingPerDay,
		Meta:                      w.Meta,
	}, nil
}

func (s *ServiceDataSource) CreateWorkspace(ctx context.Context, input CreateWorkspaceInput) (string, error) {
	ws := &types.Workspace{
		Name:           input.Name,
		Region:         input.Region,
		ChunkerID:      input.ChunkerID,
		EmbeddingModel: input.EmbeddingModel,
	}
	if err := s.Metadata.CreateWorkspace(ctx, ws); err != nil {
		return "", err
	}
	return ws.ID, nil
}

func (s *ServiceDataSource) UpdateWorkspace(ctx context.Context, id string, input UpdateWorkspaceInput) error {
	ws := &types.Workspace{
		ID:                        id,
		Name:                      input.Name,
		Region:                    input.Region,
		ChunkerID:                 input.ChunkerID,
		EmbeddingModel:            input.EmbeddingModel,
		AutoLinkEnabled:           input.AutoLinkEnabled,
		AutoLinkThreshold:         input.AutoLinkThreshold,
		AutoLinkMaxEdges:          input.AutoLinkMaxEdges,
		AutoLinkMaxIncomingPerDay: input.AutoLinkMaxIncomingPerDay,
	}
	return s.Metadata.UpdateWorkspace(ctx, ws)
}

func (s *ServiceDataSource) DeleteWorkspace(ctx context.Context, id string) error {
	return s.Metadata.DeleteWorkspace(ctx, id)
}

func (s *ServiceDataSource) ListAgents(ctx context.Context, wsID string) ([]AgentSummary, error) {
	agents, err := s.Metadata.ListAgents(ctx, wsID, 0)
	if err != nil {
		return nil, err
	}
	out := make([]AgentSummary, len(agents))
	for i, a := range agents {
		out[i] = AgentSummary{
			AgentID:          a.AgentID,
			DisplayName:      a.DisplayName,
			IdentityProvider: a.IdentityProvider,
			AgentType:        a.AgentType,
			Model:            a.Model,
			Deactivated:      !a.Active,
			CreatedAt:        a.RegisteredAt,
		}
	}
	return out, nil
}

func (s *ServiceDataSource) RegisterAgent(ctx context.Context, wsID string, req RegisterAgentInput) error {
	a := &types.Agent{
		AgentID:          req.AgentID,
		WorkspaceID:      wsID,
		DisplayName:      req.DisplayName,
		IdentityProvider: req.IdentityProvider,
		AgentType:        req.AgentType,
		Model:            req.Model,
		Active:           true,
	}
	if s.RegisterAgentFunc != nil {
		return s.RegisterAgentFunc(ctx, a, types.ConsoleAgentID)
	}
	return s.Metadata.RegisterAgent(ctx, a)
}

func (s *ServiceDataSource) DeactivateAgent(ctx context.Context, wsID, agentID string) error {
	if s.DeactivateAgentFunc != nil {
		return s.DeactivateAgentFunc(ctx, wsID, agentID, types.ConsoleAgentID)
	}
	return s.Metadata.DeactivateAgent(ctx, wsID, agentID)
}

func (s *ServiceDataSource) ListCollections(ctx context.Context, wsID string) ([]CollectionSummary, error) {
	colls, err := s.Metadata.ListCollections(ctx, wsID)
	if err != nil {
		return nil, err
	}
	out := make([]CollectionSummary, len(colls))
	for i, c := range colls {
		mems, _, _ := s.Metadata.ListMemories(ctx, wsID, c.ID, "", 10000)
		out[i] = CollectionSummary{
			ID:          c.ID,
			Name:        c.Name,
			MemoryCount: len(mems),
			CreatedAt:   c.CreatedAt,
		}
	}
	return out, nil
}

func (s *ServiceDataSource) CreateCollection(ctx context.Context, input CreateCollectionInput) (string, error) {
	c := &types.Collection{
		WorkspaceID: input.WorkspaceID,
		Name:        input.Name,
	}
	if err := s.Metadata.CreateCollection(ctx, c); err != nil {
		return "", err
	}
	return c.ID, nil
}

func (s *ServiceDataSource) DeleteCollection(ctx context.Context, id string) error {
	return s.Metadata.DeleteCollection(ctx, id)
}

func (s *ServiceDataSource) ImprintMemory(ctx context.Context, wsID string, req api.ImprintRequest) (*api.ImprintResponse, error) {
	if s.ImprintFunc == nil {
		return nil, fmt.Errorf("imprint not configured")
	}
	return s.ImprintFunc(ctx, wsID, types.ConsoleAgentID, req)
}

func (s *ServiceDataSource) UpdateMemory(ctx context.Context, wsID, memID string, req api.UpdateRequest) (*api.UpdateResponse, error) {
	if s.UpdateFunc == nil {
		return nil, fmt.Errorf("update not configured")
	}
	return s.UpdateFunc(ctx, wsID, memID, types.ConsoleAgentID, "", req)
}

func (s *ServiceDataSource) PatchMemory(ctx context.Context, wsID, memID string, req api.PatchRequest) (*api.PatchResponse, error) {
	if s.PatchFunc == nil {
		return nil, fmt.Errorf("patch not configured")
	}
	return s.PatchFunc(ctx, wsID, memID, types.ConsoleAgentID, "", req)
}

func (s *ServiceDataSource) AppendMemory(ctx context.Context, wsID, memID string, req api.AppendRequest) (*api.AppendResponse, error) {
	if s.AppendFunc == nil {
		return nil, fmt.Errorf("append not configured")
	}
	return s.AppendFunc(ctx, wsID, memID, types.ConsoleAgentID, "", req)
}

func (s *ServiceDataSource) ForgetMemory(ctx context.Context, wsID, memID string) (*api.ForgetResponse, error) {
	if s.ForgetFunc == nil {
		return nil, fmt.Errorf("forget not configured")
	}
	return s.ForgetFunc(ctx, wsID, memID, types.ConsoleAgentID)
}

func (s *ServiceDataSource) ListMemories(ctx context.Context, wsID string, limit int) ([]MemorySummary, error) {
	mems, _, err := s.Metadata.ListMemories(ctx, wsID, "", "", limit)
	if err != nil {
		return nil, err
	}
	out := make([]MemorySummary, len(mems))
	for i, m := range mems {
		out[i] = MemorySummary{
			ID:          m.ID,
			Content:     m.Content,
			ContentMD5:  m.ContentMD5,
			Watermark:   m.HeadWatermark,
			AgentID:     m.WrittenByAgentID,
			RecallReady: m.RecallReady,
			Tags:        m.Tags,
			CreatedAt:   m.CreatedAt,
			UpdatedAt:   m.UpdatedAt,
		}
	}
	return out, nil
}

func (s *ServiceDataSource) GetMemory(ctx context.Context, wsID, memID string) (*MemorySummary, error) {
	m, err := s.Metadata.GetMemory(ctx, memID)
	if err != nil {
		return nil, err
	}
	if m.WorkspaceID != wsID {
		return nil, types.ErrNotFound // indistinguishable from a missing memory
	}
	return &MemorySummary{
		ID:          m.ID,
		Content:     m.Content,
		ContentMD5:  m.ContentMD5,
		Watermark:   m.HeadWatermark,
		AgentID:     m.WrittenByAgentID,
		RecallReady: m.RecallReady,
		Tags:        m.Tags,
		CreatedAt:   m.CreatedAt,
		UpdatedAt:   m.UpdatedAt,
	}, nil
}

func (s *ServiceDataSource) GetCells(ctx context.Context, wsID, memID string) ([]CellSummary, error) {
	cells, err := s.Metadata.GetCells(ctx, wsID, memID)
	if err != nil {
		return nil, err
	}
	out := make([]CellSummary, len(cells))
	for i, c := range cells {
		out[i] = CellSummary{
			CellID:   c.CellID,
			Text:     c.Text,
			TextMD5:  c.TextMD5,
			Sequence: c.Seq,
		}
	}
	return out, nil
}

func (s *ServiceDataSource) GetEdges(ctx context.Context, wsID, memID string) ([]EdgeSummary, error) {
	if s.Graph == nil {
		return nil, nil
	}
	edges, _, err := s.Graph.Neighbors(ctx, wsID, memID, adapter.NeighborsOpts{Direction: api.GraphDirection("both")})
	if err != nil {
		return nil, err
	}
	out := make([]EdgeSummary, len(edges))
	for i, e := range edges {
		out[i] = EdgeSummary{
			EdgeID:         e.EdgeID,
			SourceMemoryID: e.SourceMemoryID,
			TargetMemoryID: e.TargetMemoryID,
			EdgeType:       string(e.EdgeType),
			Properties:     marshalProps(e.PropertiesJSON),
			AgentID:        e.CreatedByAgentID,
		}
	}
	return out, nil
}

func (s *ServiceDataSource) Recall(ctx context.Context, wsID string, query string, mode string, k int) (*api.RecallResponse, error) {
	if s.RecallFunc == nil {
		return nil, fmt.Errorf("recall not configured")
	}
	if k <= 0 {
		k = 10
	}
	req := api.RecallRequest{
		Query: query,
		Mode:  api.RecallMode(mode),
		K:     k,
	}
	return s.RecallFunc(ctx, wsID, req)
}

func (s *ServiceDataSource) RecallFull(ctx context.Context, wsID string, req api.RecallRequest) (*api.RecallResponse, error) {
	if s.RecallFunc == nil {
		return nil, fmt.Errorf("recall not configured")
	}
	if req.K <= 0 {
		req.K = 10
	}
	return s.RecallFunc(ctx, wsID, req)
}

func (s *ServiceDataSource) GraphData(ctx context.Context, wsID string, seedMemID string, depth int) (*GraphData, error) {
	if s.Graph == nil {
		return nil, fmt.Errorf("graph store not configured")
	}
	if depth <= 0 {
		depth = 2
	}

	if seedMemID != "" {
		return s.GraphTraverse(ctx, wsID, seedMemID, "both", nil, depth)
	}
	nodeCount, edgeCountByType, _ := s.Graph.Stats(ctx, wsID)

	mems, _, err := s.Metadata.ListMemories(ctx, wsID, "", "", 200)
	if err != nil {
		return nil, err
	}

	nodeSet := map[string]bool{}
	var nodes []GraphNode
	var edges []GraphEdge

	for _, m := range mems {
		nodeSet[m.ID] = true
		nodes = append(nodes, GraphNode{
			ID:   m.ID,
			Type: "memory",
		})
	}

	for _, m := range mems {
		neighborEdges, _, _ := s.Graph.Neighbors(ctx, wsID, m.ID, adapter.NeighborsOpts{
			Direction: "both",
			K:         50,
		})
		for _, e := range neighborEdges {
			if !nodeSet[e.TargetMemoryID] {
				nodeSet[e.TargetMemoryID] = true
				nodes = append(nodes, GraphNode{
					ID:   e.TargetMemoryID,
					Type: "memory",
				})
			}
			if !nodeSet[e.SourceMemoryID] {
				nodeSet[e.SourceMemoryID] = true
				nodes = append(nodes, GraphNode{
					ID:   e.SourceMemoryID,
					Type: "memory",
				})
			}
			edges = append(edges, GraphEdge{
				ID:     e.EdgeID,
				Source: e.SourceMemoryID,
				Target: e.TargetMemoryID,
				Label:  string(e.EdgeType),
			})
		}
	}

	seen := map[string]bool{}
	deduped := edges[:0]
	for _, e := range edges {
		if !seen[e.ID] {
			seen[e.ID] = true
			deduped = append(deduped, e)
		}
	}

	s.labelNodes(ctx, nodes)
	return &GraphData{
		Nodes:           nodes,
		Edges:           deduped,
		NodeCount:       nodeCount,
		EdgeCountByType: edgeCountByType,
	}, nil
}

func (s *ServiceDataSource) GraphNeighbors(ctx context.Context, wsID, memoryID, direction string, edgeTypes []string, k int) (*GraphData, error) {
	if s.Graph == nil {
		return nil, fmt.Errorf("graph store not configured")
	}
	if k <= 0 {
		k = 50
	}
	if direction == "" {
		direction = "both"
	}

	edges, headers, err := s.Graph.Neighbors(ctx, wsID, memoryID, adapter.NeighborsOpts{
		Direction: api.GraphDirection(direction),
		EdgeTypes: edgeTypes,
		K:         k,
	})
	if err != nil {
		return nil, err
	}

	nodeSet := map[string]bool{memoryID: true}
	nodes := []GraphNode{{ID: memoryID, Type: "seed"}}
	for _, h := range headers {
		if !nodeSet[h.MemoryID] {
			nodeSet[h.MemoryID] = true
			nodes = append(nodes, GraphNode{ID: h.MemoryID, Type: "neighbor"})
		}
	}

	var graphEdges []GraphEdge
	for _, e := range edges {
		if !nodeSet[e.SourceMemoryID] {
			nodeSet[e.SourceMemoryID] = true
			nodes = append(nodes, GraphNode{ID: e.SourceMemoryID, Type: "neighbor"})
		}
		if !nodeSet[e.TargetMemoryID] {
			nodeSet[e.TargetMemoryID] = true
			nodes = append(nodes, GraphNode{ID: e.TargetMemoryID, Type: "neighbor"})
		}
		graphEdges = append(graphEdges, GraphEdge{
			ID:     e.EdgeID,
			Source: e.SourceMemoryID,
			Target: e.TargetMemoryID,
			Label:  string(e.EdgeType),
		})
	}

	s.labelNodes(ctx, nodes)
	nodeCount, edgeCountByType, _ := s.Graph.Stats(ctx, wsID)
	return &GraphData{
		Nodes:           nodes,
		Edges:           graphEdges,
		NodeCount:       nodeCount,
		EdgeCountByType: edgeCountByType,
	}, nil
}

func (s *ServiceDataSource) GraphTraverse(ctx context.Context, wsID, seedMemID, direction string, edgeTypes []string, depth int) (*GraphData, error) {
	if s.Graph == nil {
		return nil, fmt.Errorf("graph store not configured")
	}
	if depth <= 0 {
		depth = 2
	}
	if direction == "" {
		direction = "both"
	}

	opts := adapter.TraverseOpts{
		Depth:     depth,
		Direction: api.GraphDirection(direction),
		EdgeTypes: edgeTypes,
		MaxEdges:  500,
	}
	result, err := s.Graph.Traverse(ctx, wsID, seedMemID, opts)
	if err != nil {
		return nil, fmt.Errorf("traverse: %w", err)
	}
	via, err := s.traverseEdges(ctx, wsID, result, opts)
	if err != nil {
		return nil, fmt.Errorf("traverse edges: %w", err)
	}

	nodeSet := map[string]bool{result.Seed.MemoryID: true}
	nodes := []GraphNode{{ID: result.Seed.MemoryID, Type: "seed"}}
	var edges []GraphEdge

	for layerIdx, layer := range result.Layers {
		layerType := fmt.Sprintf("layer_%d", layerIdx+1)
		for _, hit := range layer {
			if !nodeSet[hit.Memory.MemoryID] {
				nodeSet[hit.Memory.MemoryID] = true
				nodes = append(nodes, GraphNode{ID: hit.Memory.MemoryID, Type: layerType})
			}
			e, ok := via[hit.ViaEdgeID]
			if !ok {
				continue // the edge was removed between Traverse and Neighbors
			}
			edges = append(edges, GraphEdge{ID: e.EdgeID, Source: e.SourceMemoryID, Target: e.TargetMemoryID, Label: string(e.EdgeType)})
		}
	}

	s.labelNodes(ctx, nodes)
	nodeCount, edgeCountByType, _ := s.Graph.Stats(ctx, wsID)
	return &GraphData{
		Nodes:           nodes,
		Edges:           edges,
		NodeCount:       nodeCount,
		EdgeCountByType: edgeCountByType,
	}, nil
}

// traverseEdges resolves each hit's ViaEdgeID to its real endpoints. A
// TraverseLayer names only the edge, not the node it was reached from, so
// drawing every edge from the seed misplaced all edges beyond depth 1. The
// edges come from one Neighbors call per non-leaf node (same direction and
// types as the walk): O(nodes in layers 0..depth-1) queries, bounded by the
// traverse result itself.
func (s *ServiceDataSource) traverseEdges(ctx context.Context, wsID string, result adapter.TraverseResult, opts adapter.TraverseOpts) (map[string]types.Edge, error) {
	want := map[string]bool{}
	for _, layer := range result.Layers {
		for _, hit := range layer {
			want[hit.ViaEdgeID] = true
		}
	}
	frontier := []string{result.Seed.MemoryID}
	for i := 0; i+1 < len(result.Layers); i++ {
		for _, hit := range result.Layers[i] {
			frontier = append(frontier, hit.Memory.MemoryID)
		}
	}
	found := make(map[string]types.Edge, len(want))
	for _, id := range frontier {
		if len(found) == len(want) {
			break
		}
		edges, _, err := s.Graph.Neighbors(ctx, wsID, id, adapter.NeighborsOpts{Direction: opts.Direction, EdgeTypes: opts.EdgeTypes, K: opts.MaxEdges})
		if err != nil {
			return nil, fmt.Errorf("neighbors of %s: %w", id, err)
		}
		for _, e := range edges {
			if want[e.EdgeID] {
				found[e.EdgeID] = e
			}
		}
	}
	return found, nil
}

// labelNodes gives every node a readable memory name, loading all the
// nodes' memories in one GetMemories call. Labels are cosmetic, so a
// failed lookup keeps the short-ID labels rather than failing the graph.
func (s *ServiceDataSource) labelNodes(ctx context.Context, nodes []GraphNode) {
	ids := make([]string, len(nodes))
	for i := range nodes {
		ids[i] = nodes[i].ID
		nodes[i].Label = shortID(nodes[i].ID)
	}
	mems, err := s.Metadata.GetMemories(ctx, ids)
	if err != nil {
		return
	}
	byID := make(map[string]*types.Memory, len(mems))
	for i := range mems {
		byID[mems[i].ID] = &mems[i]
	}
	for i := range nodes {
		if m := byID[nodes[i].ID]; m != nil {
			nodes[i].Label = memoryName(m)
		}
	}
}

// memoryName is what the graph calls a memory: its title (or name, or
// uploaded file name) tag, else its first heading or non-empty line, else
// a short ID. At most 48 characters.
func memoryName(m *types.Memory) string {
	for _, k := range []string{"title", "name", "source_filename"} {
		if v := strings.TrimSpace(m.Tags[k]); v != "" {
			return clipRunes(v, 48)
		}
	}
	for _, line := range strings.SplitN(m.Content, "\n", 20) {
		if l := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#")); l != "" {
			return clipRunes(l, 48)
		}
	}
	return shortID(m.ID)
}

func shortID(id string) string { return clipRunes(id, 8) }

// clipRunes cuts s to n runes, adding "…" when it cuts.
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func (s *ServiceDataSource) GraphStats(ctx context.Context, wsID string) (int, map[string]int, error) {
	if s.Graph == nil {
		return 0, nil, fmt.Errorf("graph store not configured")
	}
	return s.Graph.Stats(ctx, wsID)
}

func (s *ServiceDataSource) LinkEdge(ctx context.Context, wsID, sourceMemID, targetMemID, edgeType string) (string, error) {
	if s.Graph == nil {
		return "", fmt.Errorf("graph store not configured")
	}
	e := types.Edge{
		WorkspaceID:      wsID,
		SourceMemoryID:   sourceMemID,
		TargetMemoryID:   targetMemID,
		EdgeType:         types.EdgeType(edgeType),
		CreatedByAgentID: types.ConsoleAgentID,
	}
	link := s.Graph.Link
	if s.LinkFunc != nil {
		link = s.LinkFunc
	}
	out, err := link(ctx, e)
	if err != nil {
		return "", err
	}
	return out.EdgeID, nil
}

func (s *ServiceDataSource) UnlinkEdge(ctx context.Context, wsID, edgeID string) error {
	if s.UnlinkFunc == nil {
		return fmt.Errorf("unlink not configured")
	}
	return s.UnlinkFunc(ctx, wsID, edgeID, types.ConsoleAgentID)
}

func (s *ServiceDataSource) GetWatermarkHistory(ctx context.Context, wsID, memID string, since time.Time) ([]types.WatermarkHistoryEntry, error) {
	return s.Metadata.GetWatermarkHistory(ctx, wsID, memID, since)
}

func (s *ServiceDataSource) UpsertTag(ctx context.Context, wsID, memID, key, value string) error {
	return s.Metadata.UpsertTag(ctx, wsID, memID, key, value)
}

func (s *ServiceDataSource) DeleteTag(ctx context.Context, wsID, memID, key string) error {
	return s.Metadata.DeleteTag(ctx, wsID, memID, key)
}

func (s *ServiceDataSource) AuditQuery(ctx context.Context, wsID, agentID string, ops []string, since, until *time.Time, cursor string, limit int) ([]api.LedgerEntry, string, error) {
	if s.Ledger == nil || !s.Ledger.Capabilities().SupportsQuery {
		return nil, "", nil
	}
	if limit <= 0 {
		limit = 50
	}
	q := adapter.LedgerQuery{
		WorkspaceID:   wsID,
		AgentID:       agentID,
		Op:            ops,
		Since:         since,
		Until:         until,
		SinceLedgerID: cursor,
		Limit:         limit,
	}
	return s.Ledger.Query(ctx, q)
}

func (s *ServiceDataSource) ListPins(ctx context.Context, wsID string) ([]PinSummary, error) {
	pins, err := s.Metadata.ListPins(ctx, wsID)
	if err != nil {
		return nil, err
	}
	out := make([]PinSummary, len(pins))
	for i, p := range pins {
		out[i] = PinSummary{
			PinID: p.PinID, Query: p.Query, Mode: p.Mode, K: p.K,
			Watermark: p.Watermark, Label: p.Label, CreatedBy: p.CreatedBy,
			CreatedAt: p.CreatedAt,
		}
	}
	return out, nil
}

func (s *ServiceDataSource) CreatePin(ctx context.Context, wsID string, query, mode string, k int, watermark, label string) (string, error) {
	p := &types.Pin{
		WorkspaceID: wsID,
		Query:       query,
		Mode:        mode,
		K:           k,
		Watermark:   watermark,
		Label:       label,
		CreatedBy:   types.ConsoleAgentID,
	}
	create := s.Metadata.CreatePin
	if s.CreatePinFunc != nil {
		create = s.CreatePinFunc
	}
	if err := create(ctx, p); err != nil {
		return "", err
	}
	return p.PinID, nil
}

func (s *ServiceDataSource) DeletePin(ctx context.Context, wsID, pinID string) error {
	if s.DeletePinFunc != nil {
		return s.DeletePinFunc(ctx, wsID, pinID, types.ConsoleAgentID)
	}
	return s.Metadata.DeletePin(ctx, wsID, pinID)
}

func (s *ServiceDataSource) HealthStatus(ctx context.Context) (*HealthInfo, error) {
	info := &HealthInfo{OK: true, Status: "ready"}

	ping := func(name string, p interface{ Ping(context.Context) error }) {
		ah := AdapterHealth{Name: name, Status: "ok"}
		start := time.Now()
		if err := p.Ping(ctx); err != nil {
			ah.Status = "down"
			ah.Error = err.Error()
			info.OK = false
		}
		ah.Latency = time.Since(start)
		info.Adapters = append(info.Adapters, ah)
	}

	ping("metadata", s.Metadata)
	if s.Vector != nil {
		ping("vector", s.Vector)
	}
	if s.Ledger != nil {
		ping("ledger", s.Ledger)
	}
	if s.Content != nil {
		ping("content", s.Content)
	}
	if s.Graph != nil {
		ping("graph", s.Graph)
	}

	if !info.OK {
		info.Status = "degraded"
	}
	return info, nil
}

func marshalProps(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	b, _ := json.Marshal(m)
	return string(b)
}
