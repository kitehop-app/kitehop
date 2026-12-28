// Package members computes device membership from verified additions and removals.
package members

type ID [32]byte

type Add struct {
	Author ID
	Target ID
}

type Remove struct {
	Author  ID
	Target  ID
	KeepIDs []ID
}

// Set contains only keys with value true.
type Set map[ID]bool

type Result struct {
	Ever      Set // Devices reachable before applying removals.
	Removed   Set // All removal targets, including unknown devices.
	Reachable Set // Devices with a surviving path from the root.
	Current   Set // Reachable devices that have not been removed.
}

// Compute uses the fixed root even when the root itself has been removed.
func Compute(root ID, adds []Add, removes []Remove) Result {
	children := make(map[ID][]ID)
	for _, a := range adds {
		children[a.Author] = append(children[a.Author], a.Target)
	}

	ever := walk(root, children, nil)
	removed, keep := revocations(ever, removes)
	reachable := walk(root, children, keep)
	current := make(Set)
	for id := range reachable {
		if !removed[id] {
			current[id] = true
		}
	}
	return Result{Ever: ever, Removed: removed, Reachable: reachable, Current: current}
}

// Visible traverses only edges carrying this record, while retaining all
// removals authorized by the original unfiltered membership graph.
func Visible(root ID, allowed []Add, removes []Remove, ever Set) Set {
	children := map[ID][]ID{}
	for _, a := range allowed {
		children[a.Author] = append(children[a.Author], a.Target)
	}
	_, keep := revocations(ever, removes)
	return walk(root, children, keep)
}

func revocations(ever Set, removes []Remove) (Set, map[ID]Set) {
	removed := make(Set)
	keep := make(map[ID]Set)
	for _, r := range removes {
		if !ever[r.Author] {
			continue
		}
		previous, exists := keep[r.Target]
		intersection := make(Set)
		for _, id := range r.KeepIDs {
			if !exists || previous[id] {
				intersection[id] = true
			}
		}
		keep[r.Target] = intersection
		removed[r.Target] = true
	}

	return removed, keep
}

func walk(root ID, children map[ID][]ID, keep map[ID]Set) Set {
	seen := Set{root: true}
	todo := []ID{root}
	for len(todo) > 0 {
		last := len(todo) - 1
		author := todo[last]
		todo = todo[:last]
		allowed, restricted := keep[author]
		for _, child := range children[author] {
			if seen[child] || (restricted && !allowed[child]) {
				continue
			}
			seen[child] = true
			todo = append(todo, child)
		}
	}
	return seen
}

// Survives returns a predicate over a fixed set of authorized removals.
// Removed intermediaries still carry reachability to children explicitly
// kept by every removal of the parent.
func Survives(removes []Remove, ever Set) func(Add) bool {
	removed, keep := revocations(ever, removes)
	return func(edge Add) bool {
		if removed[edge.Author] && !keep[edge.Author][edge.Target] {
			return false
		}
		return !removed[edge.Target] || len(keep[edge.Target]) != 0
	}
}
