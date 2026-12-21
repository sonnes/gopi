package session

// ActorKind is the kind of an [Actor].
type ActorKind string

// The kinds of an [Actor].
const (
	// ActorUser is a person who writes input.
	ActorUser ActorKind = "user"
	// ActorAgent is an agent that writes its messages and tool results.
	ActorAgent ActorKind = "agent"
	// ActorSystem is a part of the application that adds context, such
	// as a seeder or a plugin.
	ActorSystem ActorKind = "system"
)

// Actor is who wrote an [Entry]. One session can have many people and
// many agents, so the kind tells them apart, and the ID is unique in
// its kind. Name is the name to show, and Meta holds the facts of the
// application about the actor. A provider never reads an Actor.
type Actor struct {
	ID   string            `json:"id"`
	Kind ActorKind         `json:"kind"`
	Name string            `json:"name,omitempty"`
	Meta map[string]string `json:"meta,omitempty"`
}

// User returns the actor of the person with id and name.
func User(id, name string) Actor {
	return Actor{
		ID:   id,
		Kind: ActorUser,
		Name: name,
	}
}

// AgentActor returns the actor of the agent with id and name.
func AgentActor(id, name string) Actor {
	return Actor{
		ID:   id,
		Kind: ActorAgent,
		Name: name,
	}
}

// SystemActor returns the actor of the part of the application with
// id.
func SystemActor(id string) Actor {
	return Actor{
		ID:   id,
		Kind: ActorSystem,
	}
}

// Tag names the item of context that an [Entry] carries, such as a
// memory file or a section of the user. Key identifies the item, and
// Hash is the hash of its content. An agent reads the tags of its log
// to know if the model saw the current content of an item.
type Tag struct {
	Key  string `json:"key"`
	Hash string `json:"hash"`
}
