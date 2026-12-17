package server

import (
	"context"
	"time"

	"browserd/internal/domprune"
	"browserd/internal/session"
)

const (
	defaultPostActionSettleMin = 80 * time.Millisecond
	defaultPostActionSettleMax = 350 * time.Millisecond
)

// shouldIncludePostSnapshot returns whether an interactive action should auto-attach
// a compact post-action AXTree snapshot (default true unless caller passes include_snapshot=false).
func shouldIncludePostSnapshot(flag *bool) bool {
	return flag == nil || *flag
}

// attachPostActionSnapshot waits briefly for DOM/navigation settle (or explicit waitMs),
// refreshes the pruned AXTree snapshot, and attaches compact page state + diff signals to output.
// No screenshots are captured unless explicitly requested by the caller.
func attachPostActionSnapshot(
	ctx context.Context,
	sess *session.Session,
	output map[string]interface{},
	beforeURL string,
	beforePruned *domprune.PruneResult,
	waitMs int,
	includeSnapshot *bool,
) {
	if sess == nil || output == nil {
		return
	}
	if waitMs > 0 {
		if waitMs > 15000 {
			waitMs = 15000
		}
		_ = sess.ExecuteWait(ctx, time.Duration(waitMs)*time.Millisecond)
	} else if shouldIncludePostSnapshot(includeSnapshot) {
		// Brief smart settle so immediate DOM mutations / async menu renders finish before snapshotting.
		_ = sess.WaitPageSettle(ctx, defaultPostActionSettleMin, defaultPostActionSettleMax)
	}

	if curURL, uErr := sess.CurrentURL(ctx); uErr == nil && curURL != "" {
		output["url"] = curURL
	} else if u := sess.PageURL(); u != "" {
		output["url"] = u
	}

	if !shouldIncludePostSnapshot(includeSnapshot) {
		beforeAX := ""
		if beforePruned != nil {
			beforeAX = beforePruned.FormattedText
		}
		attachActionChangeSignals(output, beforeURL, sess.PageURL(), beforeAX, "")
		return
	}

	pruned, pErr := sess.PrunePage(ctx)
	afterAX := ""
	if pErr == nil && pruned != nil {
		afterAX = pruned.FormattedText
		output["snapshot_id"] = pruned.SnapshotID
		output["ax_tree"] = pruned.FormattedText
		output["tokens"] = pruned.EstimatedTokens
		if af := sess.ActiveFrameLabel(); af != "" {
			output["active_frame"] = af
		}
		if diff := domprune.ComputeAXDiff(beforePruned, pruned); diff != "" {
			output["ax_diff"] = diff
		}
	}

	beforeAX := ""
	if beforePruned != nil {
		beforeAX = beforePruned.FormattedText
	}
	afterURL, _ := output["url"].(string)
	if afterURL == "" {
		afterURL = sess.PageURL()
	}
	attachActionChangeSignals(output, beforeURL, afterURL, beforeAX, afterAX)
}

// attachDiagnosticSnapshotOnError attaches a fresh compact AXTree snapshot when an interaction
// fails (e.g. E_STALE_REF or element not found) so the Agent can self-correct in 1 turn without
// spending an extra ax_tree call.
func attachDiagnosticSnapshotOnError(ctx context.Context, sess *session.Session, output map[string]interface{}) {
	if sess == nil || output == nil {
		return
	}
	if pruned, pErr := sess.PrunePage(ctx); pErr == nil && pruned != nil {
		output["snapshot_id"] = pruned.SnapshotID
		output["ax_tree"] = pruned.FormattedText
		output["tokens"] = pruned.EstimatedTokens
	}
	if u := sess.PageURL(); u != "" {
		output["url"] = u
	}
}
