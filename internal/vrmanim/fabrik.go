package vrmanim

// FABRIK inverse kinematics over a position chain. Pure solver: input joint
// positions are copied, segment lengths are preserved from the input, the
// root stays pinned, and the end effector is driven toward the target.
// Callers convert solved positions back to bone rotations with their own
// skeleton math (direction-to-quaternion per joint).
//
// Degenerate zero-length segments are tolerated (skipped in direction
// normalization, they simply don't extend the chain).

// SolveFABRIK runs up to iterations of backward/forward reaching passes and
// returns the solved positions (new slice; input untouched). If the target
// is beyond reach, the chain stretches straight toward it.
func SolveFABRIK(positions []Vec3, target Vec3, iterations int, tolerance float32) []Vec3 {
	n := len(positions)
	if n == 0 {
		return nil
	}
	out := make([]Vec3, n)
	copy(out, positions)
	if n == 1 {
		return out
	}
	lengths := make([]float32, n-1)
	total := float32(0)
	for i := 0; i < n-1; i++ {
		lengths[i] = Length(Sub(positions[i+1], positions[i]))
		total += lengths[i]
	}
	root := out[0]
	tol2 := tolerance * tolerance
	// Unreachable: straight line from root toward target at full extension.
	if Length(Sub(target, root)) > total {
		dir := NormalizeOr(Sub(target, root), Vec3{0, -1, 0})
		for i := 1; i < n; i++ {
			out[i] = Add(out[i-1], Scale(dir, lengths[i-1]))
		}
		return out
	}
	for iter := 0; iter < iterations; iter++ {
		// Backward: place end effector at target, walk back to root.
		out[n-1] = target
		for i := n - 2; i >= 0; i-- {
			dir := NormalizeOr(Sub(out[i], out[i+1]), Vec3{0, -1, 0})
			out[i] = Add(out[i+1], Scale(dir, lengths[i]))
		}
		// Forward: pin root, walk back out restoring segment lengths.
		out[0] = root
		for i := 1; i < n; i++ {
			dir := NormalizeOr(Sub(out[i], out[i-1]), Vec3{0, -1, 0})
			out[i] = Add(out[i-1], Scale(dir, lengths[i-1]))
		}
		if d := Sub(out[n-1], target); Dot(d, d) <= tol2 {
			break
		}
	}
	return out
}
