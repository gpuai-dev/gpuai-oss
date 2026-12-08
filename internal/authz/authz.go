// Package authz holds the single role-authorization rule.
//
// Every terminate / revoke-key / mint-full-access role decision on the
// API-key public surface (internal/api/public) flows through Authorize() below.
// One rule and one table-driven test matrix give identical 403 semantics
// everywhere, so a fix cannot land at three call sites and miss the fourth.
//
// Why a standalone package: internal/api imports internal/api/public (route
// mounting), so the public package cannot import internal/api back (import
// cycle + the TestNoInternalAPIImports boundary). The rule therefore lives
// here, below every HTTP surface.
//
// Shadow-mode contract: Authorize() always computes the real
// decision; the `enforce` argument is carried back verbatim on
// Decision.Enforce so call sites can branch:
//
//   - enforce == true (the AUTHZ_ENFORCE default): callers 403 ("forbidden")
//     when !Allowed.
//   - enforce == false (shadow, AUTHZ_ENFORCE=false): callers MUST emit the
//     structured "authz decision" diff line (DecisionLogMsg) and then
//     PROCEED (do not 403). The operator greps would_deny=true enforce=false
//     in the logs to see what enforcement would refuse.
//
// Fail-closed invariants: an unknown/empty role is member; an unknown action
// is DENY; an empty principal UserID never matches a resource owner.
package authz

// Actions understood by Authorize(). Anything else is denied (fail-closed).
const (
	// ActionTerminate is instance termination: members may
	// terminate only instances they created; admin+ terminates org-wide.
	ActionTerminate = "terminate"
	// ActionRevokeKey is API-key revocation: members may revoke only
	// their own keys; admin+ revokes org-wide.
	ActionRevokeKey = "revoke_key"
	// ActionMintFullAccess is minting a full_access-scoped API key:
	// admin+ only — members can NEVER mint full_access, even "for themselves".
	ActionMintFullAccess = "mint_full_access"
	// ActionUpdate is instance mutation (rename) on the dashboard surface:
	// members may update only instances they created; admin+ org-wide. Routed
	// through Authorize() rather than an inline owner check (no inline role
	// comparisons at call sites).
	ActionUpdate = "update"
	// ActionReadAudit is reading an instance's audit/activity feed: members
	// may read only their own instances' history; admin+ org-wide. Also
	// routed through Authorize() rather than an inline owner check.
	ActionReadAudit = "read_audit"
)

// DecisionLogMsg is the fixed slog message for every Authorize() shadow/
// audit line. Operators validating shadow mode before flipping enforcement
// grep for this constant plus the would_deny/enforce fields.
const DecisionLogMsg = "authz decision"

// Principal is the authenticated actor an Authorize() decision is made about.
//
// UserID is the INTERNAL user UUID (users.user_id), never an external id —
// resource ownership columns (instances.user_id, api_keys.user_id) store the
// internal UUID, and ownership comparison must be apples-to-apples.
//
// Role is the normalized DB role string ('owner'/'admin'/'member') on the
// API-key surface, or derived from JWT claims on the session surface. IsAdmin
// is precomputed by the constructors so call sites cannot fumble the
// owner-or-admin ("admin+") rule.
type Principal struct {
	UserID  string
	Role    string
	IsAdmin bool
}

// Resource is the object of an Authorize() decision. OwnerUserID is the
// owning user's internal UUID (instance.user_id or api_key.user_id); empty
// means "no recorded owner", which never matches any principal (fail-closed).
type Resource struct {
	OwnerUserID string
}

// Decision is Authorize()'s result. Enforce mirrors the enforce argument
// so callers can branch shadow-vs-enforce without re-reading config. Reason
// is a stable machine-greppable token for the shadow diff line, never
// user-facing copy.
type Decision struct {
	Allowed bool
	Reason  string
	Enforce bool
}

// IsAdminPlus reports whether a normalized DB role carries admin-or-better
// power ("admin+", 'owner' is reserved but must already map to
// admin-equivalent power wherever it appears). Case-sensitive on purpose:
// DB roles are normalized lowercase (db.normalizeRole + the users_role_check
// constraint); any other casing is not a DB role and fails closed.
func IsAdminPlus(role string) bool {
	return role == "admin" || role == "owner"
}

// PrincipalFromAPIKey builds a Principal on the API-key public surface.
// dbRole is the role resolved from users.role (the DB — not any JWT —
// is authoritative here), attached to context by the auth middlewares. An
// empty/unrecognized role yields a member-power principal (fail-closed).
func PrincipalFromAPIKey(userID, dbRole string) Principal {
	return Principal{
		UserID:  userID,
		Role:    dbRole,
		IsAdmin: IsAdminPlus(dbRole),
	}
}

// Authorize is the single role-decision point. All
// terminate/revoke/mint authorization on both surfaces MUST route through
// this function — do not add role comparisons at call sites.
//
// Rules:
//   - admin+ (Principal.IsAdmin): ALLOW for terminate / revoke_key /
//     mint_full_access — org-wide power.
//   - mint_full_access: admin+ only; members are denied unconditionally.
//   - terminate / revoke_key / update / read_audit: members are allowed on
//     their OWN resources (p.UserID == res.OwnerUserID, both non-empty),
//     denied otherwise.
//   - any other action: DENY (fail-closed) — even for admin+. New actions
//     must be added to the switch and the test matrix in the same change.
//
// The enforce argument is carried back verbatim on the decision; it never
// changes Allowed/Reason (shadow mode must be a faithful preview).
func Authorize(p Principal, action string, res Resource, enforce bool) Decision {
	d := Decision{Enforce: enforce}

	switch action {
	case ActionMintFullAccess:
		if p.IsAdmin {
			d.Allowed = true
			d.Reason = "admin_plus"
		} else {
			d.Reason = "member_cannot_mint_full_access"
		}
	case ActionTerminate, ActionRevokeKey, ActionUpdate, ActionReadAudit:
		switch {
		case p.IsAdmin:
			d.Allowed = true
			d.Reason = "admin_plus"
		case p.UserID != "" && p.UserID == res.OwnerUserID:
			d.Allowed = true
			d.Reason = "resource_owner"
		default:
			d.Reason = "member_not_owner"
		}
	default:
		d.Reason = "unknown_action"
	}

	return d
}
