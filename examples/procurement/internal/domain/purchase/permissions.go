package purchase

const (
	PermissionRead        = OrderObject + ".read"
	PermissionReadLines   = LineObject + ".read"
	PermissionReadRules   = RuleObject + ".read"
	PermissionReadHistory = DecisionObject + ".read"
	PermissionReadQuotes  = QuoteObject + ".read"
	PermissionCreateQuote = QuoteObject + ".create"
	PermissionOpen        = OpenAction
	PermissionAmend       = AmendAction
	PermissionPublish     = PublishAction
	PermissionSubmit      = SubmitAction
	PermissionReview      = ReviewAction
	PermissionApprove     = ApproveAction
)
