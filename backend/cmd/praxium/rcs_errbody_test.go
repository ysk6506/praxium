package main

// unwrapErrorBody gives the object of an error answer ({"error": {...}}, ADR-0253) so a test reads its code, message, fix and params as fields of the answer;
// any other answer is given as it is.
func unwrapErrorBody(out map[string]any) map[string]any {
	if inner, ok := out["error"].(map[string]any); ok && len(out) == 1 {
		return inner
	}
	return out
}
