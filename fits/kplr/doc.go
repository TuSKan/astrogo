// Package kplr reads the Kepler mission's products from FITS: the Kepler
// Bonus Background (KBONUS-BKG) light curves, which measure a star in another
// target's pixels by fitting its PSF and through an aperture; the target pixel
// files, which hold each pixel of a stamp around a target at every exposure;
// and the pixel response function files, which give each CCD output's
// response to a point source. It is named for the prefix of the Kepler
// archive's file names, since package kepler solves orbits.
//
// A reader takes a [fits.File] the caller has read, so the caller chooses how
// the bytes arrive: from disk, decompressed, or over the network. It returns
// every row as the file stores it, a missing value as NaN, and leaves to the
// caller which rows to use and how to detrend them, as timeseries.Detrend
// does. The caller also releases the Arrow batches of the file's tables when
// done with the file.
//
// Times are [unit.Duration] offsets from the product's Origin, the BJD_TDB at
// which Kepler's barycentric day starts, 2454833, so a light curve goes
// straight into the timeseries packages. [PRF.ForStamp] blends a pixel
// response function for one target pixel file's stamp, the PRF that
// timeseries/pixel fits to a difference image.
package kplr
