package tsecbench

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/submit"
)

// Backend keeps platform delivery inside the engine's verify/submit/revise loop.
type Backend struct {
	Client  *Client
	Code    string
	Journal *core.SQLiteBoard
}
type rejection string

func (e rejection) Error() string            { return string(e) }
func (e rejection) RevisionFeedback() string { return string(e) }
func (e rejection) NoReplay() bool           { return true }
func (b Backend) Validate(context.Context, core.Task) error {
	if b.Client == nil || b.Code == "" || b.Journal == nil {
		return errors.New("benchmark delivery requires client, challenge and journal")
	}
	return nil
}
func candidates(data []byte) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !utf8.ValidString(line) || utf8.RuneCountInString(line) > 4096 {
			return nil, errors.New("flag must contain 1..4096 Unicode characters")
		}
		if !seen[line] {
			out = append(out, line)
			seen[line] = true
		}
	}
	if len(out) == 0 {
		return nil, errors.New("flags.txt contains no candidates")
	}
	return out, nil
}
func (b Backend) Receipt(_ core.Task, id string, data []byte) (string, error) {
	if _, err := candidates(data); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(b.Client.BaseURL + "\x00" + b.Client.Token + "\x00" + b.Code + "\x00" + id))
	payload := sha256.Sum256(data)
	return fmt.Sprintf("tsecbench:%x:%x", sum, payload), nil
}
func (b Backend) Submitter(t core.Task, id string) submit.Submitter { return flagDelivery{b, t, id} }

type flagDelivery struct {
	b  Backend
	t  core.Task
	id string
}

func (f flagDelivery) RetrySafe() bool { return true } // exact duplicate flags are safe per platform contract
func (f flagDelivery) key(flag string) string {
	sum := sha256.Sum256([]byte(f.b.Code + "\x00" + flag))
	return fmt.Sprintf("bench-answer:%x", sum)
}
func (f flagDelivery) Verify(ctx context.Context, receipt string) (bool, error) {
	prefix, err := f.b.Receipt(f.t, f.id, []byte("validation"))
	if err != nil {
		return false, err
	}
	prefix = prefix[:strings.LastIndex(prefix, ":")+1]
	if !strings.HasPrefix(receipt, prefix) || len(receipt) != len(prefix)+64 {
		return false, errors.New("invalid benchmark receipt")
	}
	all, err := f.b.Client.List(ctx)
	if err != nil {
		return false, err
	}
	for _, c := range all {
		if c.UniqueCode == f.b.Code {
			return c.IsCompleted, nil
		}
	}
	return false, errors.New("challenge absent from platform list")
}
func (f flagDelivery) Submit(ctx context.Context, data []byte) (string, error) {
	flags, err := candidates(data)
	if err != nil {
		return "", rejection(err.Error())
	}
	receipt, err := f.b.Receipt(f.t, f.id, data)
	if err != nil {
		return "", err
	}
	rejected := 0
	for _, flag := range flags {
		key := f.key(flag)
		accepted := false
		cp, e := f.b.Journal.GetCheckpoint(ctx, key)
		if e == nil {
			if e = json.Unmarshal(cp.Payload, &accepted); e != nil {
				return "", e
			}
			if !accepted {
				rejected++
			}
			continue
		}
		if !errors.Is(e, core.ErrNotFound) {
			return "", e
		}
		res, e := f.b.Client.Submit(ctx, f.b.Code, flag)
		if e != nil && !IsCode(e, CodeDuplicate) {
			return "", e
		}
		accepted = res.Correct || IsCode(e, CodeDuplicate)
		payload, _ := json.Marshal(accepted)
		if e = f.b.Journal.SetCheckpoint(ctx, key, payload); e != nil {
			return "", e
		}
		if !accepted {
			rejected++
		}
	}
	done, err := f.Verify(ctx, receipt)
	if err != nil {
		return "", err
	}
	if done {
		return receipt, nil
	}
	return "", rejection(fmt.Sprintf("平台尚未确认全部完成；本次 %d 个候选被拒绝。继续寻找缺失或正确的 flag，更新 flags.txt；保留已确认答案，勿重复猜测被拒绝的候选。", rejected))
}
