package shell

import "testing"

// fakeEnviron makes the environment the Windows view of bash is built from
// exactly vars, as the tests that fake getenv with the same map need.
func fakeEnviron(t *testing.T, vars map[string]string) {
	t.Helper()
	old := environ
	environ = func() []string {
		var out []string
		for k, v := range vars {
			out = append(out, k+"="+v)
		}
		return out
	}
	t.Cleanup(func() { environ = old })
}
