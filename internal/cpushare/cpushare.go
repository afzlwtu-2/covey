// Package cpushare gives a chat's processes either the normal share of the CPU or only what nothing else needs (the whole CPU while it is free), held by the system so it also counts for detached jobs and while Covey is offline.
package cpushare

// The CPU choices of a chat.
const (
	Default = "default" // the same scheduling as everything else on the device
	Least   = "least"   // all of the CPU while it is free, otherwise only what is left
)

// Valid says whether v is one of the choices.
func Valid(v string) bool { return v == Default || v == Least }

// Supported says whether this device can do it.
func Supported() bool { return supported() }

// Apply puts the processes pids of chat on the chosen share. It is cheap when they are there
// already, so a periodic scan can call it for processes that joined. New children follow their
// parent by themselves.
//
// Linux with a systemd user manager: the processes move into the scope covey-chat-ID.scope of
// coveyspare.slice, which the kernel runs only when no other slice wants the CPU. A process in
// its own transient unit (systemd-run) stays there, and that unit gets the same setting.
// Elsewhere (Android, servers without a user manager): the kernel's idle scheduling policy.
func Apply(chat string, pids []int, least bool) error { return apply(chat, pids, least) }
