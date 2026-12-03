// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package lpp

// Tc is the NR basic time unit 1/(480000 * 4096) s (TS 38.211 clause 4.1).
const Tc = 1.0 / (480000 * 4096)

// rxTxHalfRange is the UE Rx-Tx time difference reporting range
// -985024 Tc to 985024 Tc (TS 38.133 clause 10.1.25.3.1).
const rxTxHalfRange = 985024

// Seconds converts the report to seconds at the centre of the reported
// interval (TS 38.133 tables 10.1.25.3.1-1 to -12): value v >= 1 stands for
// -985024 Tc + (v-1) 2^k Tc up to one step more. The two end values only say
// the time is out of range: ok is false for them.
func (v RxTxReport) Seconds() (seconds float64, ok bool) {
	if v.K < -6 || v.K > 5 {
		return 0, false
	}
	var step float64
	top := rxTxTop[max(v.K, 0)]
	if v.K >= 0 {
		step = float64(int64(1) << v.K)
	} else {
		step = 1.0 / float64(int64(1)<<-v.K)
		top = rxTxTopExt[v.K+6]
	}
	if v.Value <= 0 || v.Value >= top {
		return 0, false
	}
	low := -rxTxHalfRange + float64(v.Value-1)*step
	return (low + step/2) * Tc, true
}

// ReportFor returns the report of t seconds at step 2^k Tc, k in 0..5: the
// inverse of Seconds, clamped to the end values.
func ReportFor(t float64, k int) RxTxReport {
	step := float64(int64(1) << k)
	v := int64((t/Tc+rxTxHalfRange)/step) + 1
	if t/Tc < -rxTxHalfRange {
		v = 0
	}
	return RxTxReport{K: k, Value: min(max(v, 0), rxTxTop[k])}
}
