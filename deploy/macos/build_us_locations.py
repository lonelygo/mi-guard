#!/usr/bin/env python3
"""Regenerate the two offline resources. Run by maintainers, never at app startup.

Inputs, in order:
https://download.db-ip.com/free/dbip-city-lite-2026-12.csv.gz
https://raw.githubusercontent.com/nvkelso/natural-earth-vector/ca96624a56bd078437bca8184e78163e5039ad19/geojson/ne_50m_admin_1_states_provinces_lakes.geojson

City ranges adapted from DB-IP IP to City Lite, Dec 2026, CC BY 4.0.
State outlines and names from Natural Earth 1:50m, public domain.
"""

import argparse
import csv
import gzip
import hashlib
import json
import lzma
from pathlib import Path
import socket
import struct

CITY_SHA256 = "2abbd3e236894e0ac2e4c618da9a9eb107409a9a672dc6cdb23537bb08882584"
STATE_SHA256 = "b92c3f709b691240f6320e5cd7fade78cedfa3b91ecff14cecd3de0616c764b9"
OUTPUT = Path(__file__).parent / "Resources"
# Both directory entries and range boundaries are 16-byte network-order
# addresses followed by a big-endian offset. See ExitUSLocations.swift.
ENTRY = struct.Struct(">16sI")
PAGE = 4096


def states(source):
    result = {}
    names = {}
    for feature in json.loads(source.read_bytes())["features"]:
        p = feature["properties"]
        if p["admin"] != "United States of America":
            continue
        code = p["postal"]
        names[p["name"]] = code
        geometry = feature["geometry"]
        polygons = geometry["coordinates"]
        if geometry["type"] == "Polygon":
            polygons = [polygons]
        rings = []
        for polygon in polygons:
            ring = []
            for lon, lat in polygon[0]:
                pt = [round(lon, 2), round(lat, 2)]
                if not ring or ring[-1] != pt:
                    ring.append(pt)
            if len(ring) > 3:
                rings.append(ring)
        result[code] = dict(name=p["name_zh"], center=[p["longitude"], p["latitude"]], rings=rings)
    if len(result) != 51:
        raise ValueError("incomplete US state data")
    return names, result


def near_state(lon, lat, rings):
    # Reject mislabeled coordinates (including foreign capitals). Allow a
    # small margin at coasts and borders for the simplified polygons and
    # tenth-degree grid. This is a sanity check, not a geocoder.
    for ring in rings:
        inside = False
        for (x, y), (u, v) in zip(ring, ring[1:]):
            if (y > lat) != (v > lat) and lon < x + (lat - y) * (u - x) / (v - y):
                inside = not inside
            if not (min(x, u) - 0.15 <= lon <= max(x, u) + 0.15 and
                    min(y, v) - 0.15 <= lat <= max(y, v) + 0.15):
                continue
            dx, dy = u - x, v - y
            t = ((lon - x) * dx + (lat - y) * dy) / (dx * dx + dy * dy)
            t = max(0, min(1, t))
            if (lon - x - t * dx) ** 2 + (lat - y - t * dy) ** 2 <= 0.15 ** 2:
                return True
        if inside:
            return True
    return False


def city_index(source, states_by_name, outlines):
    pages = bytearray()
    directory = bytearray()
    page = bytearray()
    labels = bytearray(b"\n")  # offset 0 means no US city
    city_offsets = {}

    def flush():
        if page:
            directory.extend(ENTRY.pack(page[:16], len(pages)))
            pages.extend(lzma.compress(page, preset=3))
            page.clear()

    def boundary(addr, offset):
        page.extend(ENTRY.pack(addr.to_bytes(16, "big"), offset))
        if len(page) == PAGE * ENTRY.size:
            flush()

    previous_end = 0
    previous_label = 0
    with gzip.open(source, "rt", newline="", encoding="utf-8") as f:
        for first, last, _, country, state, city, lat, lon in csv.reader(f):
            if country != "US" or not city or state not in states_by_name:
                continue
            family = socket.AF_INET6 if ":" in first else socket.AF_INET
            start = int.from_bytes(socket.inet_pton(family, first), "big")
            end = int.from_bytes(socket.inet_pton(family, last), "big") + 1
            if start < previous_end or end <= start:
                raise ValueError(f"unordered or invalid range at {first}")
            # Town-level display only. Discard district suffixes and round
            # coordinates to tenths of a degree, never extend a source range.
            city = " ".join(city.partition(" (")[0].split())
            code = states_by_name[state]
            x, y = round(float(lon), 1), round(float(lat), 1)
            text = f"{city}\t{code}\t{y:.1f}\t{x:.1f}\n".encode()
            if text not in city_offsets:
                if near_state(x, y, outlines[code]["rings"]):
                    city_offsets[text] = len(labels)
                    labels.extend(text)
                else:
                    city_offsets[text] = 0
            label = city_offsets[text]
            if not label:
                continue
            if previous_end < start:
                boundary(previous_end, 0)
            if previous_end < start or previous_label != label:
                boundary(start, label)
            previous_end, previous_label = end, label
    boundary(previous_end, 0)
    flush()
    count = len(directory) // ENTRY.size
    if count == 0:
        raise ValueError("no US cities")
    return struct.pack(">4sII", b"USC1", count, len(pages)) + directory + pages + labels


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("csv_gz", type=Path)
    parser.add_argument("geojson", type=Path)
    args = parser.parse_args()
    for src, expected in [(args.csv_gz, CITY_SHA256), (args.geojson, STATE_SHA256)]:
        if hashlib.sha256(src.read_bytes()).hexdigest() != expected:
            raise ValueError(f"unexpected input version: {src}")
    names, outlines = states(args.geojson)
    index = city_index(args.csv_gz, names, outlines)
    (OUTPUT / "us-cities.dat").write_bytes(index)
    outlines = json.dumps(outlines, ensure_ascii=False, separators=(",", ":"), sort_keys=True)
    (OUTPUT / "us-states.json").write_text(outlines + "\n", encoding="utf-8")
    print(f"{len(index):,} bytes of city data, {len(outlines):,} characters of state outlines")


if __name__ == "__main__":
    main()
