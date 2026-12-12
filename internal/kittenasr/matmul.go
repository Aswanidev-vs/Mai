package kittenasr

import (
	"math"
	"runtime"
	"sync"

	"gonum.org/v1/gonum/blas"
	"gonum.org/v1/gonum/blas/blas32"
)

// parallel runs fn(i) for i in [0,n) split across CPU workers.
func parallel(n int, fn func(i int)) {
	if n <= 0 {
		return
	}
	workers := runtime.GOMAXPROCS(0)
	if workers > n {
		workers = n
	}
	if workers <= 1 {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	var wg sync.WaitGroup
	chunk := (n + workers - 1) / workers
	for w := 0; w < workers; w++ {
		lo, hi := w*chunk, minInt((w+1)*chunk, n)
		if lo >= hi {
			break
		}
		wg.Add(1)
		go func(lo, hi int) {
			defer wg.Done()
			for i := lo; i < hi; i++ {
				fn(i)
			}
		}(lo, hi)
	}
	wg.Wait()
}

// dot4 computes a·b with four independent accumulators, breaking the
// single-FMA latency chain the Go compiler will not split (measured ~2x
// the scalar loop). a and b must have equal length.
func dot4(a, b []float32) float32 {
	n := len(a)
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+3 < n; i += 4 {
		s0 += a[i] * b[i]
		s1 += a[i+1] * b[i+1]
		s2 += a[i+2] * b[i+2]
		s3 += a[i+3] * b[i+3]
	}
	s := (s0 + s1) + (s2 + s3)
	for ; i < n; i++ {
		s += a[i] * b[i]
	}
	return s
}

// matVec computes y = W x where W is [out, in] row-major. y and x may not alias W.
func matVec(w, x, y []float32, out, in int) {
	parallel(out, func(o int) {
		y[o] = dot4(w[o*in:(o+1)*in], x)
	})
}

// matVecBias computes y = W x + b.
func matVecBias(w, x, b, y []float32, out, in int) {
	matVec(w, x, y, out, in)
	if b != nil {
		for i := range y {
			y[i] += b[i]
		}
	}
}

// gemmMinRows is the row count at or above which matMulRows uses Gonum's
// Sgemm. Below it the existing parallel loop avoids Gonum's goroutine
// overhead on tiny shapes (e.g. the 13-row conv_out).
const gemmMinRows = 16

// matMulRows computes Y[t] = W X[t] for each row t of X [rows, in];
// Y is [rows, out], W is [out, in].
func matMulRows(w, x, y []float32, rows, out, in int) {
	if rows >= gemmMinRows {
		// Y [rows,out] = X [rows,in] * W^T, W is [out,in] row-major.
		// Equivalent to Sgemm(NoTrans, Trans, rows, out, in, 1, x, in, w, in, 0, y, out).
		// Called once here (never inside parallel); Gonum spawns its own goroutines.
		blas32.Gemm(blas.NoTrans, blas.Trans, 1,
			blas32.General{Rows: rows, Cols: in, Stride: in, Data: x},
			blas32.General{Rows: out, Cols: in, Stride: in, Data: w},
			0,
			blas32.General{Rows: rows, Cols: out, Stride: out, Data: y})
		return
	}
	parallel(rows, func(t int) {
		xr := x[t*in : (t+1)*in]
		yr := y[t*out : (t+1)*out]
		for o := 0; o < out; o++ {
			yr[o] = dot4(w[o*in:(o+1)*in], xr)
		}
	})
}

// addBiasRows adds bias b (length cols) to each row of x [rows, cols] in place.
func addBiasRows(x []float32, rows, cols int, b []float32) {
	if b == nil {
		return
	}
	for t := 0; t < rows; t++ {
		row := x[t*cols : (t+1)*cols]
		for i := range row {
			row[i] += b[i]
		}
	}
}

// layerNormRows applies LayerNorm (with weight/bias, eps) to each row in place.
func layerNormRows(x []float32, rows, cols int, weight, bias []float32, eps float32) {
	parallel(rows, func(t int) {
		row := x[t*cols : (t+1)*cols]
		var mean float32
		for _, v := range row {
			mean += v
		}
		mean /= float32(cols)
		var variance float32
		for _, v := range row {
			d := v - mean
			variance += d * d
		}
		variance /= float32(cols)
		inv := float32(1) / float32(math.Sqrt(float64(variance+eps)))
		for i, v := range row {
			row[i] = (v-mean)*inv*weight[i] + bias[i]
		}
	})
}

// rmsNorm applies RMSNorm to a single vector in place (weight may be nil).
func rmsNorm(x, weight []float32, eps float32) {
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+3 < len(x); i += 4 {
		s0 += x[i] * x[i]
		s1 += x[i+1] * x[i+1]
		s2 += x[i+2] * x[i+2]
		s3 += x[i+3] * x[i+3]
	}
	sum := (s0 + s1) + (s2 + s3)
	for ; i < len(x); i++ {
		sum += x[i] * x[i]
	}
	inv := float32(1) / float32(math.Sqrt(float64(sum/float32(len(x)))+float64(eps)))
	if weight != nil {
		for i := range x {
			x[i] = x[i] * inv * weight[i]
		}
	} else {
		for i := range x {
			x[i] *= inv
		}
	}
}

// rmsNormRows applies RMSNorm (weight may be nil) to each row in place.
func rmsNormRows(x []float32, rows, cols int, weight []float32, eps float32) {
	parallel(rows, func(t int) {
		rmsNorm(x[t*cols:(t+1)*cols], weight, eps)
	})
}

func gelu(x float32) float32 {
	return 0.5 * x * (1 + float32(math.Erf(float64(x)/math.Sqrt2)))
}

func silu(x float32) float32 {
	return x / (1 + float32(math.Exp(-float64(x))))
}

func geluSlice(x []float32) {
	for i := range x {
		x[i] = gelu(x[i])
	}
}

// softmaxInPlace replaces v with softmax(v).
func softmaxInPlace(v []float32) {
	max := v[0]
	for _, x := range v[1:] {
		if x > max {
			max = x
		}
	}
	var sum float32
	for i := range v {
		v[i] = float32(math.Exp(float64(v[i] - max)))
		sum += v[i]
	}
	inv := 1 / sum
	for i := range v {
		v[i] *= inv
	}
}
