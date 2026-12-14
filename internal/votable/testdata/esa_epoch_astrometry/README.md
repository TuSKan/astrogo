# One Gaia DR4 epoch-astrometry product, two ways

This directory holds Barnard's star's Gaia DR4 epoch astrometry, source
`Gaia DR4 4472832822427129472`, as ESA's DataLink service
(`https://gea.esac.esa.int/data-server/data`) served it on 2026-12-14 in two
serializations:

| file | `FORMAT` | serialization |
| --- | --- | --- |
| `binary2.xml` | `votable` | VOTable BINARY2 |
| `tabledata.xml` | `votable_plain` | VOTable TABLEDATA |

Each is the product's access URL as ESA's DataLink `links` service lists it for
the source, `RETRIEVAL_TYPE=EPOCH_ASTROMETRY`, with a `FORMAT` added. Both are
stored exactly as served, with LF line endings.

## What the product holds

One row per transit, 68 of them, and 33 fields. 18 of the fields are variable
arrays (`arraysize="*"`) with one element per CCD: `long` (`obs_time_tcb`),
`double` (`scan_pos_angle` and the centroid positions), `float` (the colour
factors and the errors), `short` (`ccd_proc_flags`, `gates`) and `boolean`
(`used_by_agis_al`, `used_by_agis_ac`). Sixteen hold 10 elements in every row.
`centroid_pos_ac` and `centroid_pos_error_ac` are empty in every row. The other
15 fields are scalars per transit.

- `obs_time_tcb` is in nanoseconds, in the frame the document's `TIMESYS`
  declares: TCB, barycentric, `timeorigin="2455197.5"`, which is J2010.0.
- `centroid_pos_al`, `centroid_pos_ac` and `calculated_pos_ac` are, in ESA's
  descriptions, local plane coordinates, in milliarcseconds. The document's
  `PARAM`s `ra0` and `dec0` are the "reference point", and equal the source's
  `ra` and `dec` in `gaiadr4.gaia_source`. `source_id` and `solution_id` are
  `PARAM`s too.
- `source_dist_to_last_ci` holds a `NaN` inside an array.
- The same four transits have null `obs_time_bary_corr`, `zeta`,
  `parallax_factor_al` and `parallax_factor_ac`.
- TABLEDATA writes a boolean as `F` for a scalar and as `false` inside an
  array. Both spellings are the VOTable specification's.

`TestBinary2MatchesESAsEpochAstrometry` requires the BINARY2 decoding to hold,
element by element, what ESA wrote in TABLEDATA. It also requires the fixture
to keep the cases it is for: an array of each of those datatypes, an empty
array, a `NaN` inside an array and a null scalar.

To fetch them again (Gaia DR4 is a fixed release, so the values do not change):

```sh
for f in votable votable_plain; do
  curl -s "https://gea.esac.esa.int/data-server/data?ID=Gaia+DR4+4472832822427129472&RETRIEVAL_TYPE=EPOCH_ASTROMETRY&LINKING_PARAMETER=SOURCE_ID&FORMAT=$f"
done
```

This work has made use of data from the European Space Agency (ESA) mission
Gaia (https://www.cosmos.esa.int/gaia), processed by the Gaia Data Processing
and Analysis Consortium (DPAC, https://www.cosmos.esa.int/web/gaia/dpac/consortium).
Gaia data are released under CC BY-SA 3.0 IGO.
