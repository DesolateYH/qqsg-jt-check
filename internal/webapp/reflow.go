package webapp

// shouldAutoReflow decides whether a name-only edit may be learned as an alias.
// It requires an engine raw_name, an after-name that is an existing member, and
// a raw_name that is not itself an existing member (so a misread string that is
// actually some other real person is never swallowed).
//
// memberNorm reports whether a normalized name is an existing roster member.
// The caller is responsible for excluding the edited record's own current name
// from that set: right after recognition the misread raw_name has itself become
// a member (it is the record being corrected), and that must not block learning.
func shouldAutoReflow(rawName, afterName string, memberNorm func(string) bool) bool {
	rawNorm := normalizeName(rawName)
	afterNorm := normalizeName(afterName)
	if rawNorm == "" || afterNorm == "" || rawNorm == afterNorm {
		return false
	}
	if !memberNorm(afterNorm) {
		return false
	}
	if memberNorm(rawNorm) {
		return false
	}
	return true
}
