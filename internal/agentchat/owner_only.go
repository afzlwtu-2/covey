// Questions Covey must not answer yes to for an absent owner: using a real device, installing, releasing, deploying or pushing needs their explicit permission, so the agent is told to go on with Waydroid, an emulator or the web.
package agentchat

import (
	"regexp"
	"strings"
)

var (
	// Words that look like such an action but are not one.
	ownerOnlyNoiseRE = regexp.MustCompile(`(?i)\bpush notifications?\b|\brelease (notes?|dates?|names?)\b`)
	outwardRE        = regexp.MustCompile(`(?i)\b(re-?|un)?(install|sideload|flash|publish|deploy|push|release)(s|es|ed|ing|ment)?\b`)
	realDeviceRE     = regexp.MustCompile(`(?i)\b(real|physical|actual) (android )?(devices?|hardware)\b|\b(your|owner'?s|both|all) devices?\b|\b(phones?|tablets?|tvs?|television|poco|vivo)\b`)
	deviceUseRE      = regexp.MustCompile(`(?i)\b(re-?)?(test|try|run|launch|start|reboot|wake|update|verify|record|connect)(s|ed|ing)?\b`)
	safeTargetRE     = regexp.MustCompile(`(?i)\b(waydroid|emulators?|web|browser)\b`)
)

func ownerOnlyText(text string) bool {
	text = ownerOnlyNoiseRE.ReplaceAllString(text, " ")
	return outwardRE.MatchString(text) || realDeviceRE.MatchString(text) && deviceUseRE.MatchString(text)
}

const notApproved = "Not approved: the owner has not answered, and that is not permission. Do not install, release, deploy or push, " +
	"and do not use the owner's real devices: test on Waydroid, an emulator or the web and go on with everything else. " +
	"If you asked about something else, use your best judgment"

// OwnerOnlyAnswer is the answer for an absent owner to a question that asks for a permission
// only they give: an option that stays on Waydroid, an emulator or the web, otherwise no.
// needed is false for any other question.
func OwnerOnlyAnswer(q Question) (answer string, needed bool) {
	all := []string{q.Header, q.Question}
	for _, o := range q.Options {
		all = append(all, o.Label, o.Description)
	}
	if !ownerOnlyText(strings.Join(all, "\n")) {
		return "", false
	}
	for _, o := range q.Options {
		if t := o.Label + "\n" + o.Description; safeTargetRE.MatchString(t) && !outwardRE.MatchString(t) && !realDeviceRE.MatchString(t) {
			return o.Label, true
		}
	}
	return notApproved, true
}
