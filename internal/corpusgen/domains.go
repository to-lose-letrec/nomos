package corpusgen

import "math/rand"

// domain is a technical-domain vocabulary. Every domain is an ENGINEERING
// SPEC's vocabulary — we vary the technical subject (traffic control, battery
// management, auth, deploy, payment), never the document class. This keeps the
// corpus in-distribution for Nomos, which parses specs, not regulatory prose.
//
// Each domain supplies the lexical material the generator needs to build
// constraints:
//
//   - Actor: the subject of a constraint ("the controller", "the charger").
//   - Actions: imperative verb phrases, each a candidate (actor, action) pair.
//   - StateVar / StateVals: a SYMBOLIC condition variable and the values it
//     ranges over (used for == antecedents, e.g. mode == "emergency").
//   - NumVar / NumThreshold: a NUMERIC condition variable and a threshold
//     (used for >/<= antecedents and for definitional gap plants).
//   - DefinedState: a single-word state term the spec DEFINES via NumVar
//     crossing NumThreshold (e.g. "congested" when queue_depth > 64). This is
//     what the gap plant keys on.
//   - TimingTrigger: the event a timing bound is measured from.
type domain struct {
	Name          string
	Actor         string
	Actions       []string
	StateVar      string
	StateVals     []string
	NumVar        string
	NumThreshold  int
	DefinedState  string
	TimingTrigger string
}

// domains is the registry. A handful of distinct technical domains, each a
// plausible engineering spec. Order is fixed so seeded selection is stable.
var domains = []domain{
	{
		Name:          "traffic-control",
		Actor:         "the signal controller",
		Actions:       []string{"hold the red phase", "advance the green phase", "flash the amber phase", "extend the pedestrian interval", "preempt the cycle"},
		StateVar:      "intersection_mode",
		StateVals:     []string{"normal", "emergency", "maintenance"},
		NumVar:        "queue_length",
		NumThreshold:  20,
		DefinedState:  "congested",
		TimingTrigger: "detector actuation",
	},
	{
		Name:          "battery-management",
		Actor:         "the battery controller",
		Actions:       []string{"open the main contactor", "balance the cells", "derate the charge current", "engage the cooling loop", "log a thermal event"},
		StateVar:      "pack_mode",
		StateVals:     []string{"idle", "charging", "discharging"},
		NumVar:        "cell_temperature_c",
		NumThreshold:  55,
		DefinedState:  "overheated",
		TimingTrigger: "fault assertion",
	},
	{
		Name:          "auth",
		Actor:         "the auth service",
		Actions:       []string{"issue an access token", "revoke the session", "log the authentication event", "challenge for a second factor", "rotate the refresh token"},
		StateVar:      "account_status",
		StateVals:     []string{"active", "suspended", "pending"},
		NumVar:        "failed_attempts",
		NumThreshold:  5,
		DefinedState:  "locked",
		TimingTrigger: "sign-in attempt",
	},
	{
		Name:          "deploy",
		Actor:         "the release controller",
		Actions:       []string{"promote the canary", "roll back the deployment", "drain the old replicas", "scale up the new replicas", "publish the build artifacts"},
		StateVar:      "rollout_phase",
		StateVals:     []string{"staging", "canary", "production"},
		NumVar:        "error_budget_pct",
		NumThreshold:  10,
		DefinedState:  "degraded",
		TimingTrigger: "health-check failure",
	},
	{
		Name:          "payment",
		Actor:         "the payment processor",
		Actions:       []string{"capture the authorization", "refund the transaction", "settle the batch", "place a hold on the account", "emit a ledger entry"},
		StateVar:      "transaction_state",
		StateVals:     []string{"authorized", "captured", "voided"},
		NumVar:        "risk_score",
		NumThreshold:  80,
		DefinedState:  "flagged",
		TimingTrigger: "authorization receipt",
	},
}

// domainByName looks a domain up by Name. Returns (zero, false) when absent.
func domainByName(name string) (domain, bool) {
	for _, d := range domains {
		if d.Name == name {
			return d, true
		}
	}
	return domain{}, false
}

// pickDomain deterministically selects a domain, honouring opts.Domains when
// non-empty. With an empty allow-list every registered domain is eligible. The
// selection is driven entirely by r, so a seeded rand yields a stable choice.
func pickDomain(r *rand.Rand, allow []string) domain {
	if len(allow) == 0 {
		return domains[r.Intn(len(domains))]
	}
	// Resolve the allow-list to concrete domains, skipping unknown names.
	var eligible []domain
	for _, name := range allow {
		if d, ok := domainByName(name); ok {
			eligible = append(eligible, d)
		}
	}
	if len(eligible) == 0 {
		// Allow-list named only unknown domains; fall back to the full set so
		// Generate never panics on a typo.
		return domains[r.Intn(len(domains))]
	}
	return eligible[r.Intn(len(eligible))]
}
