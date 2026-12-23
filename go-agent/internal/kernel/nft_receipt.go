package kernel

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// One outstanding receipt per meter. A new table cannot overtake a receipt
// which the panel has not yet committed. Local restores have no recipient.
const localMeterScope = "local"

type nftReceipt struct {
	ID          string    `json:"id"`
	Scope       string    `json:"scope"`
	Epoch       string    `json:"epoch,omitempty"`
	Flushed     []Counter `json:"flushed,omitempty"`
	NewCounters []Counter `json:"newCounters,omitempty"`
}

func newNftReceipt(scope string, res nftSyncResult) *nftReceipt {
	return &nftReceipt{
		ID: newEpoch() + newEpoch(), Scope: scope, Epoch: res.flushedEpoch,
		Flushed: res.flushed, NewCounters: res.newCounters,
	}
}

// Older state files have neither field. A partial journal must never look
// like a successful empty snapshot, even when it is syntactically valid JSON.
func (s nftState) validateJournal() error {
	if next := s.Prepared; next != nil {
		if s.Pending != nil || next.Prepared != nil || next.Pending == nil ||
			(next.Epoch != "" && next.Marker != next.Pending.ID) {
			return errors.New("计量切换记录不完整")
		}
		s = *next
	}
	if p := s.Pending; p != nil {
		if id, err := hex.DecodeString(p.ID); err != nil || len(id) != 16 || s.Signature == "" ||
			(len(p.Flushed) == 0) != (p.Epoch == "") {
			return errors.New("待结算计量回执不完整")
		}
	}
	return nil
}

// A prepared record alone cannot say which side of nft -f a crash occurred
// on. Only the new table has the transaction's unhooked marker chain.
func (n *nftCounters) recoverPrepared(ctx context.Context, exists bool) error {
	next := n.state.Prepared
	applied := false
	if !exists {
		// Deletion committed. If both non-empty generations vanished (e.g.
		// host reboot), settle the saved final sample before recreating.
		applied = next.Epoch == "" || len(next.Pending.Flushed) != 0
	} else {
		marker, err := liveMeterMarker(ctx)
		if err != nil {
			return err
		}
		switch {
		case next.Marker != "" && marker == next.Marker:
			applied = true
		case marker != n.state.Marker:
			return errors.New("无法确认 nft 计量表的切换状态")
		}
	}
	if applied {
		return n.saveState(*next)
	}
	// The old table is still counting. Drop only the unexecuted plan and
	// re-read its counters instead of reusing an outdated prepared sample.
	old := n.state
	old.Prepared = nil
	return n.saveState(old)
}

func liveMeterMarker(ctx context.Context) (string, error) {
	out, err := nftRunner(ctx, "", "list", "table", "inet", nftTable)
	if err != nil {
		return "", err
	}
	return meterMarker(out)
}

func meterMarker(out []byte) (string, error) {
	var marker string
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[0] != "chain" {
			continue
		}
		if id, ok := strings.CutPrefix(strings.Trim(fields[1], `"`), "flzx_tx_"); ok {
			if marker != "" || id == "" {
				return "", errors.New("nft 计量表标记异常")
			}
			marker = id
		}
	}
	return marker, nil
}

func (n *nftCounters) pendingPrior(ports []Port, scope string) (nftSyncResult, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stateErr != nil {
		return nftSyncResult{}, false, n.stateErr
	}
	if n.state.Prepared == nil && n.state.Pending == nil {
		return nftSyncResult{}, false, nil
	}
	if err := nftAvailable(); err != nil {
		n.lastErr = nftUnavailableText(err)
		if errors.Is(err, errNftDenied) {
			return nftSyncResult{}, false, err
		}
		return nftSyncResult{}, false, fmt.Errorf("未安装 nftables: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exists, err := n.tableExists(ctx)
	if err != nil {
		n.lastErr = err.Error()
		return nftSyncResult{}, false, err
	}
	if n.state.Prepared != nil {
		if err := n.recoverPrepared(ctx, exists); err != nil {
			return nftSyncResult{}, false, err
		}
	}
	if n.state.Pending == nil {
		return nftSyncResult{}, false, nil
	}
	if exists && n.state.Marker != "" {
		marker, err := liveMeterMarker(ctx)
		if err != nil {
			return nftSyncResult{}, false, err
		}
		if marker != n.state.Marker {
			return nftSyncResult{}, false, errors.New("待结算回执与当前 nft 计量表不一致")
		}
	}
	rules := expandPorts(ports)
	sig := hashString(nftScript(rules))
	p := n.state.Pending
	prior := sig != n.state.Signature || exists != (n.state.Epoch != "") || scope != p.Scope
	if !prior {
		return nftSyncResult{}, false, nil
	}
	if scope == "" {
		if p.Scope != "" && p.Scope != localMeterScope || sig != n.state.Signature {
			return nftSyncResult{}, false, errors.New("请使用支持计量回执确认的主控完成结算")
		}
		return nftSyncResult{}, false, nil
	}
	res, err := n.deliverReceipt(scope, sig, exists)
	if err != nil {
		return nftSyncResult{}, false, err
	}
	return res, true, nil
}

func (n *nftCounters) deliverReceipt(scope, signature string, exists bool) (nftSyncResult, error) {
	p := n.state.Pending
	prior := signature != n.state.Signature || exists != (n.state.Epoch != "") || scope != p.Scope
	res := nftSyncResult{
		flushed: p.Flushed, flushedEpoch: p.Epoch, newCounters: p.NewCounters,
		receiptID: p.ID, prior: prior,
	}
	if scope == "" {
		// A legacy panel has no acknowledgement command. Never let it erase
		// an outstanding receipt negotiated with an upgraded panel.
		if p.Scope != "" && p.Scope != localMeterScope || signature != n.state.Signature {
			return nftSyncResult{}, errors.New("请使用支持计量回执确认的主控完成结算")
		}
		if err := n.clearReceipt(); err != nil {
			return nftSyncResult{}, err
		}
		res.receiptID, res.prior = "", false
	}
	return res, nil
}

func (n *nftCounters) confirmReceipt(id string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stateErr != nil {
		return n.stateErr
	}
	if n.state.Prepared != nil || id == "" || (n.state.Pending != nil && n.state.Pending.ID != id) {
		return errors.New("计量回执不匹配")
	}
	if n.state.Pending == nil {
		return nil
	}
	return n.clearReceipt()
}

func (n *nftCounters) clearReceipt() error {
	state := n.state
	state.Pending = nil
	return n.saveState(state)
}
