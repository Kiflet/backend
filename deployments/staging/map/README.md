# Staging's map

`kiflet.pmtiles` is the world as far as zoom 6, around Addis Ababa: enough to
test that a map is served. It is Protomaps' build of 27 December 2026, from
OpenStreetMap: © OpenStreetMap contributors, under the
[Open Database License](https://www.openstreetmap.org/copyright). Made with:

```bash
pmtiles extract https://build.protomaps.com/20261227.pmtiles kiflet.pmtiles \
  --bbox=38.7,8.95,38.8,9.05 --maxzoom=6
```

For the whole map on staging, `MAP_DIR=deployments/staging/map scripts/map.sh`
replaces it; don't commit that one.
