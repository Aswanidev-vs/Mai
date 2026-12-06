package main

import "testing"

func TestBlendMorphsAppliesExpressionWeights(t *testing.T) {
	base := []characterVertex{
		{Pos: [3]float32{0, 0, 0}, Normal: [3]float32{0, 0, 1}},
		{Pos: [3]float32{1, 1, 1}, Normal: [3]float32{0, 0, 1}},
	}
	m := characterMesh{
		Vertices:     append([]characterVertex{}, base...),
		BaseVertices: base,
		// Target 0 pushes both vertices +1 in Z and -1 in normal Z.
		MorphPositions: [][]float32{{0, 0, 1, 0, 0, 1}},
		MorphNormals:   [][]float32{{0, 0, -1, 0, 0, -1}},
		MorphWeights:   []float32{0},
		MorphSources:   [][]morphSource{{{Expression: "aa", Weight: 1}}},
	}
	d := &characterData{
		Meshes:      []characterMesh{m},
		ExprWeights: map[string]float32{"aa": 0.5},
	}

	d.blendMorphs()
	if got := d.Meshes[0].MorphWeights[0]; got != 0.5 {
		t.Fatalf("weight = %f, want 0.5", got)
	}
	if got := d.Meshes[0].Vertices[0].Pos[2]; got != 0.5 {
		t.Fatalf("vertex Z = %f, want 0.5", got)
	}
	if got := d.Meshes[0].Vertices[0].Normal[2]; got != 0.5 {
		t.Fatalf("normal Z = %f, want 0.5", got)
	}

	// Weights clamp at 1 even if the expression sum exceeds it.
	d.setExpression("aa", 1)
	d.blendMorphs()
	if got := d.Meshes[0].MorphWeights[0]; got != 1 {
		t.Fatalf("clamped weight = %f, want 1", got)
	}

	// Clearing the expression restores the base vertices exactly.
	d.setExpression("aa", 0)
	d.blendMorphs()
	if d.Meshes[0].Vertices[0] != base[0] {
		t.Fatalf("vertex = %+v, want base %+v", d.Meshes[0].Vertices[0], base[0])
	}
}

func TestSetExpressionClamps(t *testing.T) {
	d := &characterData{}
	d.setExpression("happy", 2)
	if d.ExprWeights["happy"] != 1 {
		t.Fatalf("got %f, want 1", d.ExprWeights["happy"])
	}
	d.setExpression("happy", -1)
	if d.ExprWeights["happy"] != 0 {
		t.Fatalf("got %f, want 0", d.ExprWeights["happy"])
	}
}
