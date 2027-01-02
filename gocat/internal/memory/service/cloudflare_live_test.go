package service

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/joho/godotenv"
	"gocat/internal/memory/model"
)

// Explicit opt-in only. This exercises the real billable API with fixed
// public examples; never point the test service at an existing data dir.
func TestCloudflareLiveSearch(t *testing.T) {
	if os.Getenv("GOCAT_TEST_WORKERS_AI") != "1" {
		t.Skip("requires explicit Workers AI opt-in")
	}
	cfg, err := godotenv.Read("../../../.env")
	if err != nil {
		t.Fatal("missing test configuration")
	}
	s, _, _ := newTestService(t)
	s.cfg.CloudflareAccountID = cfg["CLOUDFLARE_ACCOUNT_ID"]
	s.cfg.WorkersAIToken = cfg["CF_API_TOKEN_WORKERAI"]
	s.cfg.SemanticEnabled = true
	if s.PrepareSemanticSearch() == nil {
		t.Fatal("missing credentials")
	}
	pairs := [][2]string{
		{"寒冬里如何防止水管冻裂：用保温材料包裹室外管道。", "How to protect plumbing from freezing?"},
		{"Texture baking transfers surface details from high-poly geometry onto a low-poly mesh.", "怎么把高模表面细节烘焙到低模？"},
		{"定期备份数据库，并在独立环境恢复以核对可用性。", "How to verify a database backup?"},
		{"Train tickets can be refunded at the station before departure.", "发车前去哪里退火车票？"},
		{"饭后刷牙有助于减少牙菌斑。", "How to improve dental hygiene?"},
		{"A compass helps hikers find north in a forest.", "在树林中如何辨别北方？"},
	}
	var ids []string
	for i, pair := range pairs {
		id := submitTask(t, s, model.SubmitInput{Content: pair[0], SourceMessageID: "live-" + strconv.Itoa(i)})
		claimTask(t, s, id, WorkerOwner)
		out := applyPlan(t, s, id, WorkerOwner, model.WritePlan{Summary: "测试", Operations: []model.PlanOperation{{
			Action: "create", Title: pstr(pair[0]), Summary: pstr(pair[0]), Type: pstr("note"), Body: pstr(pair[0]),
		}}})
		ids = append(ids, out.Documents[0].ID)
	}
	if n, err := s.refreshSemantic(t.Context()); err != nil || n != len(ids) {
		t.Fatalf("indexed %d: %v", n, err)
	}
	for i, pair := range pairs {
		start := time.Now()
		hits, err := s.Search(t.Context(), model.SearchRequest{Query: pair[1]})
		t.Logf("case %d: %v, %d hits", i, time.Since(start), len(hits))
		if err != nil || len(hits) == 0 || hits[0].DocumentID != ids[i] {
			t.Errorf("case %d missed: %v", i, err)
		}
	}
}
