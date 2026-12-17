package fk2

// Kind is a tag spec kind.
type Kind string

// Tag spec kinds.
const (
	Standard Kind = "standard"
	Constant Kind = "constant"
)

// TagSpec is one tag of a ring (spec 11.2). Nil pointer fields are unset.
type TagSpec struct {
	Name     string
	Kind     Kind    // default Standard
	Instance *string // fixed instance
	Version  *int64  // constants
	Prefix   *string
	Handler  Handler
}

// RingDefaults are the ring-level defaults (spec 11.3).
type RingDefaults struct {
	Prefix  *string
	Handler Handler
}

// Ring is a named template that builds keys (spec 11).
type Ring struct {
	cfg      *Config
	name     string
	defaults RingDefaults
	specs    []TagSpec
}

// NewRing defines a ring against the Default config.
func NewRing(name string, defaults RingDefaults, specs ...TagSpec) (*Ring, error) {
	return Default.NewRing(name, defaults, specs...)
}

// NewRing defines a ring against this config. Duplicate or empty tag names are
// invalid_input.
func (c *Config) NewRing(name string, defaults RingDefaults, specs ...TagSpec) (*Ring, error) {
	seen := map[string]bool{}
	for _, s := range specs {
		if s.Name == "" || seen[s.Name] {
			return nil, newErr(CodeInvalidInput, "ring tag names must be non-empty and unique (%q)", s.Name)
		}
		seen[s.Name] = true
	}
	return &Ring{cfg: c, name: name, defaults: defaults, specs: append([]TagSpec(nil), specs...)}, nil
}

// Key builds a key. instances maps tag name to the instance for tags without a
// fixed one. Merge order for prefix and handler (spec 11.4): tag spec, ring
// default, config default. A standard tag with no resolvable instance is
// bad_request (spec 11.5).
func (r *Ring) Key(group string, instances map[string]string) (*Key, error) {
	k := &Key{cfg: r.cfg, name: r.name, group: group, ringPrefix: r.defaults.Prefix}
	for _, s := range r.specs {
		o := &tagOpts{cfg: r.cfg}
		switch {
		case s.Prefix != nil:
			o.prefix = s.Prefix
		case r.defaults.Prefix != nil:
			o.prefix = r.defaults.Prefix
		}
		switch {
		case s.Handler != nil:
			o.handler = s.Handler
		case r.defaults.Handler != nil:
			o.handler = r.defaults.Handler
		}
		constant := s.Kind == Constant
		var instance string
		if s.Instance != nil {
			instance = *s.Instance
		} else if v, ok := instances[s.Name]; ok {
			instance = v
		} else if !constant {
			return nil, newErr(CodeBadRequest, "no instance for tag %q", s.Name)
		}
		if s.Version != nil {
			o.version = s.Version
		}
		t, err := buildTagWith(constant, s.Name, instance, o)
		if err != nil {
			return nil, err
		}
		k.tags = append(k.tags, t)
	}
	return k, nil
}
