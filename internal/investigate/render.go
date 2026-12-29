package investigate

import (
	"fmt"
	"strings"

	"github.com/giannisalinetti/stackrox-baseline-curator/internal/review"
)

func (r Report) Counts() (suspicious, unassessed int) {
	for _, f := range r.Findings {
		if f.Assessment == "suspicious" {
			suspicious++
		}
		if f.Failure != "" {
			unassessed++
		}
	}
	return suspicious, unassessed
}

func (r Report) Markdown(e review.Evidence) []byte {
	return r.ReviewMarkdown(e, e.Draft())
}
func (r Report) ReviewMarkdown(e review.Evidence, p review.Proposal) []byte {
	var b strings.Builder
	suspicious, unassessed := r.Counts()
	fmt.Fprintf(&b, "## Investigation\n\nProvider: %s · model: %s · complete: **%t** · calls: %d\n\n", review.Label(r.Provider), review.Label(r.Model), r.Complete, r.Calls)
	fmt.Fprintf(&b, "**%d suspicious · %d uncertain · %d unassessed** (deployment-relative rows, not incident counts). Model verdicts are advisory; see the proposal for proposed changes. Check intent and reverse effects before changing either endpoint.\n\n", suspicious, len(r.Findings)-suspicious-unassessed, unassessed)
	for _, d := range r.Discrepancies {
		fmt.Fprintf(&b, "**Observed baseline mismatch:** %s is learned, but the reverse entry %s is explicitly forbidden. Verify the change history at both endpoints.\n\n", d.Learned, d.Forbidden)
	}
	for i, f := range r.Findings {
		flow := e.Flows[i]
		title := "Uncertain"
		if f.Assessment == "suspicious" {
			title = "Suspicious"
		}
		if f.Failure != "" {
			title = "Unassessed — " + f.Failure
		}
		src, dst := flow.DeploymentID, flow.Peer.ID
		if flow.Ingress {
			src, dst = dst, src
		}
		fmt.Fprintf(&b, "### %s · %s → %s · %s:%d\n\nSeverity: %s · confidence: %s · evidence: %s\n\n%s\n\n**Hypothesis:** %s\n\n**Follow-up:** %s\n\n", title, review.Label(src), review.Label(dst), review.Label(flow.Protocol), flow.Port, f.Severity, f.Confidence, strings.Join(f.Evidence, ", "), f.Explanation, f.Hypothesis, f.FollowUp)
	}
	return e.RenderDecisions(b.String(), "Connection evidence", p)
}
