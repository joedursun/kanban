package kanban

import (
	"context"
	"regexp"
	"strings"
)

// DefaultAgentName is the name of an agent actor that gives no name.
const DefaultAgentName = "agent"

// Actor is the writer of a change. The name is self-reported and is not a security control.
type Actor struct {
	Kind Author `json:"kind"`
	Name string `json:"name"`
}

// UserActor returns the actor of the human user. It is the default actor.
func UserActor() Actor { return Actor{Kind: AuthorUser, Name: string(AuthorUser)} }

// AgentActor returns the agent actor with the given name.
func AgentActor(name string) Actor { return Actor{Kind: AuthorAgent, Name: name} }

var actorName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Validate returns an invalid error for field "actor" when the kind or the name is not valid.
// Kind user has only the name user. Kind agent cannot have the name user.
func (a Actor) Validate() error {
	switch {
	case a.Kind == AuthorUser && a.Name != string(AuthorUser):
		return invalid("actor", "actor of kind user must have the name user, not %q", a.Name)
	case a.Kind == AuthorAgent && a.Name == string(AuthorUser):
		return invalid("actor", "the name user belongs only to the user actor")
	case a.Kind != AuthorUser && a.Kind != AuthorAgent:
		return invalid("actor", "unknown actor kind %q, valid kinds: %s, %s", a.Kind, AuthorUser, AuthorAgent)
	case !actorName.MatchString(a.Name):
		return invalid("actor", "invalid actor name %q, a name must match %s", a.Name, actorName)
	}
	return nil
}

// ParseActor parses "user", "agent", "agent:NAME" or a bare agent NAME and validates the result.
func ParseActor(v string) (Actor, error) {
	var a Actor
	switch kind, name, named := strings.Cut(v, ":"); {
	case v == string(AuthorUser):
		a = UserActor()
	case v == string(AuthorAgent):
		a = AgentActor(DefaultAgentName)
	case named && kind == string(AuthorAgent):
		a = AgentActor(name)
	case !named:
		a = AgentActor(v)
	default:
		return Actor{}, invalid("actor", "invalid actor %q, valid forms: user, agent, agent:NAME, NAME", v)
	}
	if err := a.Validate(); err != nil {
		return Actor{}, err
	}
	return a, nil
}

type actorKey struct{}

// WithActor returns a copy of ctx that carries a.
func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a)
}

// ActorFrom returns the actor of ctx, or UserActor when ctx has none.
func ActorFrom(ctx context.Context) Actor {
	if a, ok := ctx.Value(actorKey{}).(Actor); ok {
		return a
	}
	return UserActor()
}
