---
type: Fixed
pr: 1397
---
**A transfer that is cut off is not the end of the file.** It is an error that matches `io.ErrUnexpectedEOF`. `fits.Read` and `fits.ReadAt` returned the HDUs that had arrived, with no error, and `spk.NewReader` called the kernel corrupt.
