package access

// Problem contains only a public status and a stable, non-sensitive reason.
type Problem struct {
	Status int
	Code   string
}

func (p Problem) Error() string { return p.Code }
