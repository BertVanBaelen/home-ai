package gateway

// Kind is the shape of a task: the request, the answer and its validation.
type Kind string

// KindChoose picks one option from a list, or none.
const KindChoose Kind = "choose"

// Profile is a named, built-in bundle a client entry points at. The caller
// cannot pick another one: the installer chooses it in the options.
type Profile struct {
	Name string
	Kind Kind
}

var profiles = map[string]Profile{
	"saldo-categorise": {Name: "saldo-categorise", Kind: KindChoose},
}

// LookupProfile returns the built-in profile of that name.
func LookupProfile(name string) (Profile, bool) {
	p, ok := profiles[name]
	return p, ok
}
