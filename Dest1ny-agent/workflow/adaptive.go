package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/memory"
)

type progressReview struct {
	Continue       bool              `json:"continue"`
	Reason         string            `json:"reason"`
	NextHypothesis string            `json:"next_hypothesis"`
	EvidenceIDs    []string          `json:"evidence_ids"`
	SeenFacts      []string          `json:"seen_facts,omitempty"`
	Artifacts      map[string]string `json:"artifacts,omitempty"`
}

// Review is an independent, read-only assessment; model activity alone earns no extension.
func (a *Agent) Review(ctx context.Context, g core.Graph, trigger string) error {
	var previous progressReview
	cp, err := a.Board.GetCheckpoint(ctx, "adaptive_review")
	if err == nil {
		if err = json.Unmarshal(cp.Payload, &previous); err != nil {
			return err
		}
	} else if !errors.Is(err, core.ErrNotFound) {
		return err
	}
	seen := map[string]bool{}
	for _, id := range previous.SeenFacts {
		seen[id] = true
	}
	newIDs := map[string]bool{}
	for _, fact := range g.Facts {
		if !seen[fact.ID] && fact.Source != "origin" && fact.Source != "goal" && fact.Source != "review_hint" && fact.Source != "verification" && fact.Source != "prior_generation" {
			newIDs[fact.ID] = true
		}
	}
	artifacts, err := artifactDigests(a.Root)
	if err != nil {
		return err
	}
	input, _ := json.Marshal(struct {
		Trigger   string
		Graph     core.Graph
		Previous  progressReview
		Artifacts map[string]string
	}{trigger, memory.View(g, "failed hypotheses evidence progress", 32), previous, artifacts})
	raw, err := a.Provider.Complete(ctx, "progress_review", `你是独立的自适应进展复核者，使用新的上下文。可用只读工具核对工作目录证据。Graph中的陈述不是自动被验证的事实。比较上次复核、实际文件和失败路线：文字变更、工具调用次数和检查点更新本身不算进展；有依据地排除假设也算进展。耗时长不是暂停理由。若有新增证据或一个具体且有依据、未被否定的可验证假设，则继续；否则暂存，禁止虚构成功。若继续必须说明下一步及依据，不能只改写前一假设。返回单个JSON {"continue":true或false,"reason":"证据及判断","next_hypothesis":"具体下一步，无方向则空","evidence_ids":["本次新增事实ID"]}。不得提交、不得修改文件。`, string(input))
	if err != nil {
		return err
	}
	var required struct {
		Continue *bool `json:"continue"`
	}
	if err = json.Unmarshal([]byte(raw), &required); err != nil {
		return fmt.Errorf("invalid progress review: %w", err)
	}
	if required.Continue == nil {
		return errors.New("progress review must explicitly specify continue")
	}
	var decision progressReview
	if err = json.Unmarshal([]byte(raw), &decision); err != nil {
		return fmt.Errorf("invalid progress review: %w", err)
	}
	if strings.TrimSpace(decision.Reason) == "" {
		return errors.New("progress review requires reason")
	}
	genuine := false
	for _, id := range decision.EvidenceIDs {
		if !newIDs[id] {
			return errors.New("progress review cites absent or previously reviewed evidence")
		}
		genuine = true
	}
	changed := false
	for name, digest := range artifacts {
		if previous.Artifacts[name] != digest {
			changed = true
		}
	}
	// File changes support a review but never independently force continuation.
	if decision.Continue && !genuine && strings.TrimSpace(decision.NextHypothesis) == "" {
		return errors.New("continuation requires new cited evidence or a testable hypothesis")
	}
	if decision.Continue && !genuine && !changed && previous.NextHypothesis != "" && strings.TrimSpace(previous.NextHypothesis) == strings.TrimSpace(decision.NextHypothesis) {
		decision.Continue = false
		decision.Reason = "独立复核重复了上一假设，且没有新增证据或文件变化；暂存等待重新评估。"
	}
	decision.Artifacts = artifacts
	for _, fact := range g.Facts {
		decision.SeenFacts = append(decision.SeenFacts, fact.ID)
	}
	data, _ := json.Marshal(decision)
	if err = a.Board.SetCheckpoint(ctx, "adaptive_review", data); err != nil {
		return err
	}
	if !decision.Continue {
		return &core.Pause{Reason: decision.Reason}
	}
	_, err = a.Board.CreateFact(ctx, core.Fact{Source: "review_hint", Kind: "hypothesis", Confidence: .1, Description: decision.Reason + "\n待验证的新方向：" + decision.NextHypothesis})
	return err
}

func artifactDigests(root string) (map[string]string, error) {
	out := map[string]string{}
	var used int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if path == root {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if d.Name() == "previous" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		name := d.Name()
		if name == "resume.json" || strings.HasPrefix(name, "board.db") || strings.HasPrefix(name, "state.json") {
			return nil
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		if !info.Mode().IsRegular() || info.Size() > 4<<20 || used+info.Size() > 16<<20 || len(out) >= 128 {
			return nil
		}
		f, e := os.Open(path)
		if e != nil {
			return e
		}
		h := sha256.New()
		_, e = io.Copy(h, io.LimitReader(f, 4<<20))
		f.Close()
		if e != nil {
			return e
		}
		used += info.Size()
		out[rel] = fmt.Sprintf("%x", h.Sum(nil))
		return nil
	})
	return out, err
}

// ExportResume keeps hypotheses separate from observations, and preserves answer deduplication.
func (a *Agent) ExportResume(ctx context.Context) ([]byte, error) {
	pending, err := a.Board.PendingActions(ctx)
	if err != nil {
		return nil, err
	}
	if len(pending) > 0 {
		return nil, core.ErrActionUncertain
	}
	g, err := a.Board.Graph(ctx)
	if err != nil {
		return nil, err
	}
	view := memory.View(g, "resume failed hypotheses evidence", 32)
	saved := view.Checkpoints
	view.Checkpoints = saved
	for _, cp := range g.Checkpoints {
		if strings.HasPrefix(cp.Phase, "bench-answer:") || cp.Phase == "adaptive_review" {
			view.Checkpoints = append(view.Checkpoints, cp)
		}
	}
	return json.Marshal(view)
}
func (a *Agent) RestoreResume(ctx context.Context, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var g core.Graph
	if err = json.Unmarshal(data, &g); err != nil {
		return err
	}
	for _, f := range g.Facts {
		if f.Source == "origin" || f.Source == "goal" {
			continue
		}
		if _, err = a.Board.CreateFact(ctx, core.Fact{Source: "prior_generation", Kind: "historical_observation", Confidence: .3, Description: "上个环境的记录，地址和依赖环境的结论必须重新验证：" + f.Description}); err != nil {
			return err
		}
	}
	for _, it := range g.Intents {
		if _, err = a.Board.CreateFact(ctx, core.Fact{Source: "prior_generation", Kind: "historical_method", Confidence: .3, Description: fmt.Sprintf("上轮方法（%s）：%s；不要未经验证重放环境操作", it.Status, it.Description)}); err != nil {
			return err
		}
	}
	for _, cp := range g.Checkpoints {
		if !strings.HasPrefix(cp.Phase, "bench-answer:") {
			if _, err = a.Board.CreateFact(ctx, core.Fact{Source: "prior_generation", Kind: "historical_checkpoint", Confidence: .3, Description: "历史检查点（仅作线索，勿重放）：" + string(cp.Payload)}); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(cp.Phase, "bench-answer:") {
			if err = a.Board.SetCheckpoint(ctx, cp.Phase, cp.Payload); err != nil {
				return err
			}
		}
	}
	return nil
}
