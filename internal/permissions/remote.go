package permissions

// RemoteTarget is populated only by the registered adapter. Model arguments
// and provider-safe aliases cannot identify an approval's destination.
type RemoteTarget struct {
	Server string
	Origin string
	Name   string
}

func RemoteTargetFor(tool any) RemoteTarget {
	t, ok := tool.(interface {
		ServerName() string
		RemoteOrigin() string
		RemoteToolName() string
	})
	if !ok || t.RemoteOrigin() == "" {
		return RemoteTarget{}
	}
	return RemoteTarget{Server: t.ServerName(), Origin: t.RemoteOrigin(), Name: t.RemoteToolName()}
}

func (p *Policy) WithRemoteApproval(alias string, target RemoteTarget) *Policy {
	if target.Origin == "" || target.Server == "" || target.Name == "" || alias == "" {
		return p
	}
	out := p.WithRule(alias, DecisionAllow)
	out.rules[len(out.rules)-1].Remote = target
	return out
}
