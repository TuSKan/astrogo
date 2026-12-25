package testutil

import "encoding/binary"

// SegmentKernel is an SPK kernel that declares one segment, of target about
// center in the NAIF frame of that number, and holds no data for it: a file
// record and a summary record. It serves a test that needs a kernel to be there
// and not what is in it.
func SegmentKernel(target, center, frame uint32) []byte {
	const record = 1024

	kernel := make([]byte, 2*record)
	order := binary.LittleEndian
	order.PutUint32(kernel[8:], 2)  // doubles in a summary
	order.PutUint32(kernel[12:], 6) // integers in one
	order.PutUint32(kernel[76:], 2) // the summaries are in record 2
	copy(kernel[88:], "LTL-IEEE")

	summary := kernel[record:]
	order.PutUint64(summary[16:], 0x3ff0000000000000) // 1, as a double

	for i, v := range []uint32{target, center, frame, 2, 1000, 2000} {
		order.PutUint32(summary[40+4*i:], v)
	}

	return kernel
}
