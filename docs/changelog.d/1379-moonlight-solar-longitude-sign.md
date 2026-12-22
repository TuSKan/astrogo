---
type: Fixed
pr: 1379
---
**`ScatteredMoonlight` gave ROLO the Sun's selenographic longitude with the wrong sign**, so moonlight was too faint before full Moon and too bright after it, by 0.14 mag in V at a 90° phase angle. `magnitude.ROLOGeometry.SolarLongitude` documented the same wrong sign: code that calls `ROLOReflectance` directly must pass it positive before full Moon.
