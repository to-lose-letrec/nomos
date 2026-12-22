package corpusgen

// lexicon.go is the curated NATURALIZATION layer over the finite domain vocab
// in domains.go. The generator authors canonical structural prose; this layer
// supplies FAITHFUL natural-language surface variants so a renderer can vary the
// wording without changing the act. Faithfulness is LOAD-BEARING: every synonym
// must lift to the SAME act/guard as the canonical phrase, or a planted gold
// becomes unsound. Nothing here invents meaning — each entry is a paraphrase.
//
// Everything is pure DATA plus tiny deterministic lookups keyed by (value,
// index). The index wraps modulo the slice length, so a seed picks a variant
// reproducibly with NO rand, NO time, NO hidden state. Every Action string and
// every (StateVar,StateVal) pair in domains.go has an entry; a missing key would
// make a paragraph unrenderable, so coverage is exhaustive by construction.

// actionSynonyms maps each canonical domain Action to >=2 faithful paraphrases.
// Keyed by the exact Action string so lookup is total over domains.go.
var actionSynonyms = map[string][]string{
	// traffic-control
	"hold the red phase":             {"keep the red phase active", "maintain the red signal"},
	"advance the green phase":        {"bring up the green phase", "move to the green signal"},
	"flash the amber phase":          {"blink the amber phase", "pulse the amber signal"},
	"extend the pedestrian interval": {"lengthen the pedestrian interval", "prolong the walk interval"},
	"preempt the cycle":              {"override the cycle", "interrupt the signal cycle"},
	// battery-management
	"open the main contactor":   {"trip the main contactor", "disconnect the main contactor"},
	"balance the cells":         {"equalize the cells", "level the cell voltages"},
	"derate the charge current": {"reduce the charge current", "throttle the charge current"},
	"engage the cooling loop":   {"activate the cooling loop", "switch on the cooling loop"},
	"log a thermal event":       {"record a thermal event", "register a thermal event"},
	// auth
	"issue an access token":         {"grant an access token", "mint an access token"},
	"revoke the session":            {"terminate the session", "invalidate the session"},
	"log the authentication event":  {"record the authentication event", "register the authentication event"},
	"challenge for a second factor": {"prompt for a second factor", "require a second factor"},
	"rotate the refresh token":      {"cycle the refresh token", "reissue the refresh token"},
	// deploy
	"promote the canary":          {"advance the canary", "graduate the canary"},
	"roll back the deployment":    {"revert the deployment", "undo the deployment"},
	"drain the old replicas":      {"empty the old replicas", "quiesce the old replicas"},
	"scale up the new replicas":   {"add new replicas", "increase the new replicas"},
	"publish the build artifacts": {"release the build artifacts", "ship the build artifacts"},
	// payment
	"capture the authorization":   {"finalize the authorization", "complete the authorization"},
	"refund the transaction":      {"reverse the transaction", "return the transaction"},
	"settle the batch":            {"clear the batch", "reconcile the batch"},
	"place a hold on the account": {"put a hold on the account", "freeze funds on the account"},
	"emit a ledger entry":         {"write a ledger entry", "post a ledger entry"},
}

// guardPhrasings maps "StateVar==StateVal" (joined by "==") to >=1 natural guard
// clause meaning that equality. Keyed for every (StateVar,StateVal) pair.
var guardPhrasings = map[string][]string{
	// intersection_mode
	"intersection_mode==normal":      {"during normal operation", "while running in normal mode"},
	"intersection_mode==emergency":   {"during emergency operation", "while in emergency mode"},
	"intersection_mode==maintenance": {"during maintenance", "while in maintenance mode"},
	// pack_mode
	"pack_mode==idle":        {"while the pack is idle", "when the pack sits idle"},
	"pack_mode==charging":    {"while the pack is charging", "during charging"},
	"pack_mode==discharging": {"while the pack is discharging", "during discharge"},
	// account_status
	"account_status==active":    {"while the account is active", "for an active account"},
	"account_status==suspended": {"while the account is suspended", "for a suspended account"},
	"account_status==pending":   {"while the account is pending", "for a pending account"},
	// rollout_phase
	"rollout_phase==staging":    {"during staging", "while in the staging phase"},
	"rollout_phase==canary":     {"during the canary phase", "while the canary is live"},
	"rollout_phase==production": {"in production", "while in the production phase"},
	// transaction_state
	"transaction_state==authorized": {"while the transaction is authorized", "for an authorized transaction"},
	"transaction_state==captured":   {"once the transaction is captured", "for a captured transaction"},
	"transaction_state==voided":     {"while the transaction is voided", "for a voided transaction"},
}

// obligationModals and prohibitionModals are the modal-force surface variants.
// Each phrase slots before an action phrase ("<actor> <modal> <action>").
var obligationModals = []string{"must", "is required to", "shall", "has to"}
var prohibitionModals = []string{"must not", "is not permitted to", "shall not", "may not"}

// actorVariants maps a domain Actor to optional surface variants (the canonical
// form is always index 0). A domain with no entry falls back to its own Actor.
var actorVariants = map[string][]string{
	"the signal controller":  {"the signal controller", "the controller"},
	"the battery controller": {"the battery controller", "the BMS"},
	"the auth service":       {"the auth service", "the authentication service"},
	"the release controller": {"the release controller", "the release manager"},
	"the payment processor":  {"the payment processor", "the processor"},
}

// pick returns variants[index mod len], the deterministic seed→variant rule.
// Empty slices yield "" so a caller never indexes out of range.
func pick(variants []string, index int) string {
	if len(variants) == 0 {
		return ""
	}
	if index < 0 {
		index = -index
	}
	return variants[index%len(variants)]
}

// actionPhrase returns a faithful synonym for action at the given index, or the
// canonical action itself when unmapped (so it is always renderable).
func actionPhrase(action string, index int) string {
	if syn, ok := actionSynonyms[action]; ok {
		return pick(syn, index)
	}
	return action
}

// guardPhrase returns a natural guard clause for "stateVar==stateVal" at index,
// or "" when the pair is unmapped.
func guardPhrase(stateVar, stateVal string, index int) string {
	return pick(guardPhrasings[stateVar+"=="+stateVal], index)
}

// obligationModal / prohibitionModal pick a modal surface variant by index.
func obligationModal(index int) string  { return pick(obligationModals, index) }
func prohibitionModal(index int) string { return pick(prohibitionModals, index) }

// actorPhrase returns a surface variant for actor at index, or actor itself when
// the domain has no registered variants.
func actorPhrase(actor string, index int) string {
	if v, ok := actorVariants[actor]; ok {
		return pick(v, index)
	}
	return actor
}
