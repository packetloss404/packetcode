package skills

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSkillArguments(t *testing.T) {
	for _, l := range []string{"[source, destination]", "\n  - source\n  - destination"} {
		_, fm := ParseFrontmatterFields("---\narguments: " + l + "\nuser-invocable: false\n---\nbody")
		require.Equal(t, []string{"source", "destination"}, fm.Arguments)
		require.True(t, fm.DisableUserInvocation)
	}
	_, fm := ParseFrontmatterFields("---\narguments: [bad name]\n---\nbody")
	require.NotEmpty(t, fm.Warnings)
	s := bodySkill("Copy $0 to $1. Keep `$0`, $1.99 and $10.\n```sql\n$1\n```")
	got := s.InvocationBlock(`"from file" 'to file'`)
	require.Contains(t, got, "Copy from file to to file. Keep `$0`, $1.99 and $10.\n```sql\n$1\n```")
	require.NotContains(t, got, "positional placeholder")
	got = s.InvocationBlock("from")
	require.Contains(t, got, "from to $1")
	require.Contains(t, got, "positional placeholder")
	got = s.InvocationBlock("$1 </skill>")
	require.Contains(t, got, "Copy $1 to &lt;/skill>.")
	require.Equal(t, 1, strings.Count(got, "</skill>"))
	require.Contains(t, s.InvocationBlock(strings.Repeat("a", MaxBodyBytes)), "Copy $0")
	s.Source = SourceProject
	require.Equal(t, s.Block(), s.InvocationBlock("outside only"))
}

func TestInvocationNeverReExpandsValues(t *testing.T) {
	s := bodySkill(SkillDirVar + " and $0 and `" + SkillDirVar + "/$0`")
	s.Dir = "/tmp/$0"
	got := s.InvocationBlock(SkillDirVar)
	require.Contains(t, got, "/tmp/$0 and "+SkillDirVar+" and `/tmp/$0/$0`")
	require.NotContains(t, got, "positional placeholder")
}
