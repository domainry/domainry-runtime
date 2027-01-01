package purchase

import "errors"

const (
	RuleObject     = "purchase_rule"
	DecisionObject = "purchase_decision"
	PublishAction  = "purchase.publish_rule"
	SubmitAction   = "purchase.submit"
	ReviewAction   = "purchase.review"
	ApproveAction  = "purchase.approve"
	PendingReview  = "pending_review"
	PendingManager = "pending_manager"
	Approved       = "approved"
)

var (
	ErrInvalidRule   = errors.New("invalid purchase threshold")
	ErrRuleVersion   = errors.New("purchase rule changed")
	ErrNoRule        = errors.New("no purchase rule published")
	ErrWrongApprover = errors.New("approval path does not match the pending order")
	ErrSelfApproval  = errors.New("applicant cannot approve their own order")
	ErrNotApplicant  = errors.New("only the applicant can submit this order")
)

// Rule is immutable after publication. Each tenant has one sequence for
// purchase submission. The zero value represents an unpublished rule.
type Rule struct {
	Version    int64 `json:"rule_version"`
	LimitCents int64 `json:"limit_cents"`
}

func (r Rule) Next(expected, limit int64) (Rule, error) {
	if expected != r.Version || expected < 0 || expected >= MaxInteger {
		return Rule{}, ErrRuleVersion
	}
	if limit < 1 || limit > MaxInteger {
		return Rule{}, ErrInvalidRule
	}
	if r.LimitCents == limit {
		return Rule{}, ErrNoChange
	}
	return Rule{Version: expected + 1, LimitCents: limit}, nil
}

func (r Rule) Valid() bool {
	return r.hasPublishedVersion() && r.LimitCents > 0 && r.LimitCents <= MaxInteger
}

func (r Rule) hasPublishedVersion() bool {
	return r.Version > 0 && r.Version <= MaxInteger
}

func (r Rule) route(total int64) string {
	if total > r.LimitCents {
		return PendingManager
	}
	return PendingReview
}

// Decision records the approved transition's facts. The caller cannot
// specify the route, amount, applicant, reviewer or rule in the payload.
type Decision struct {
	OrderID    string
	From       string
	To         string
	Revision   int64
	Applicant  string
	Actor      string
	TotalCents int64
	Rule       Rule
}

func (o Order) Submit(expected int64, applicant string, rule Rule) (Decision, error) {
	if err := o.CheckDraft(expected); err != nil {
		return Decision{}, err
	}
	if applicant == "" || applicant != o.header.Applicant {
		return Decision{}, ErrNotApplicant
	}
	if !rule.Valid() {
		return Decision{}, ErrNoRule
	}
	return o.decision(applicant, rule.route(o.header.TotalCents), rule)
}

func (o Order) Approve(expected int64, reviewer, lane string) (Decision, error) {
	h := o.header
	if h.Revision != expected {
		return Decision{}, ErrRevision
	}
	if h.Applicant == "" || reviewer == "" || reviewer == h.Applicant {
		return Decision{}, ErrSelfApproval
	}
	if h.Status != lane || (lane != PendingReview && lane != PendingManager) {
		return Decision{}, ErrWrongApprover
	}
	if !h.Rule.Valid() || h.Rule.route(h.TotalCents) != lane {
		return Decision{}, ErrIncomplete
	}
	// Never consult the latest rule here. Pending orders keep their terms.
	return o.decision(reviewer, Approved, h.Rule)
}

func (o Order) decision(actor, to string, rule Rule) (Decision, error) {
	h := o.header
	if h.Revision >= MaxInteger {
		return Decision{}, ErrRevision
	}
	return Decision{OrderID: h.ID, From: h.Status, To: to, Revision: h.Revision + 1, Applicant: h.Applicant, Actor: actor, TotalCents: h.TotalCents, Rule: rule}, nil
}
