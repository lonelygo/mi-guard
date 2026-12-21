import Compression
import Darwin
import Foundation

struct ExitUSCity: Hashable {
    let name, state: String
    let coordinate: FlightCoordinate
    var title: String { "\(name), \(state)" }
    var stateName: String { ExitUSState.all[state]?.name ?? state }

    static func lookup(_ address: String) -> ExitUSCity? {
        ExitUSIndex.bundled?.city(for: address)
    }
}

struct ExitUSState: Decodable {
    let name: String
    let center: [Double]
    let rings: [[[Double]]]

    static let all: [String: ExitUSState] = {
        guard let url = Bundle.main.url(forResource: "us-states", withExtension: "json"),
              let data = try? Data(contentsOf: url) else { return [:] }
        return (try? JSONDecoder().decode([String: ExitUSState].self, from: data)) ?? [:]
    }()
}

/// DB-IP IP to City Lite (CC BY 4.0), US ranges only. A sorted directory
/// locates one compressed page of range starts. A zero label offset marks a
/// gap. See build_us_locations.py for the reproducible resource format.
struct ExitUSIndex {
    static let bundled = Bundle.main.url(forResource: "us-cities", withExtension: "dat")
        .flatMap { try? Data(contentsOf: $0, options: .mappedIfSafe) }
        .flatMap(ExitUSIndex.init)

    private let data: Data
    private let pages, labels: Int
    private static let header = 12, stride = 20
    private let cache = NSCache<NSNumber, NSData>()

    init?(_ data: Data) {
        guard data.startIndex == 0, data.count >= Self.header, data.starts(with: "USC1".utf8) else { return nil }
        let count = data.cityOffset(at: 4)
        let begin = Self.header + count * Self.stride
        let end = begin + data.cityOffset(at: 8)
        guard count > 0, begin < end, end < data.count else { return nil }
        self.data = data
        pages = begin
        labels = end
        cache.countLimit = 8
    }

    func city(for ip: String) -> ExitUSCity? {
        guard let key = Self.key(ip),
              let entry = Self.find(key, in: data, from: Self.header, to: pages) else { return nil }
        let start = pages + data.cityOffset(at: entry + 16)
        let end = entry + Self.stride < pages ? pages + data.cityOffset(at: entry + Self.stride + 16) : labels
        guard start < end, end <= labels, let page = decompress(start..<end),
              let row = Self.find(key, in: page, from: 0, to: page.count) else { return nil }
        let offset = labels + page.cityOffset(at: row + 16)
        guard offset > labels, offset < data.count,
              let limit = data[offset...].prefix(512).firstIndex(of: 10) else { return nil }
        let fields = String(decoding: data[offset..<limit], as: UTF8.self).split(separator: "\t")
        guard fields.count == 4, fields[1].count == 2, let lat = Double(fields[2]), let lon = Double(fields[3]) else { return nil }
        let coordinate = FlightCoordinate(latitude: lat, longitude: lon)
        guard coordinate.isValid else { return nil }
        return ExitUSCity(name: String(fields[0]), state: String(fields[1]), coordinate: coordinate)
    }

    private static func key(_ address: String) -> [UInt8]? {
        var bytes = [UInt8](repeating: 0, count: 16)
        guard !address.utf8.contains(0) else { return nil }
        if inet_pton(AF_INET6, address, &bytes) == 1 {
            // IPv4 occupies the low 32 bits. Do not conflate IPv6 ::x with IPv4 x.
            if bytes.prefix(12).allSatisfy({ $0 == 0 }) { return nil }
            if bytes.prefix(10).allSatisfy({ $0 == 0 }), bytes[10] == 255, bytes[11] == 255 {
                bytes[10] = 0
                bytes[11] = 0
            }
            return bytes
        }
        var v4 = in_addr()
        guard inet_pton(AF_INET, address, &v4) == 1 else { return nil }
        withUnsafeBytes(of: v4) { bytes.replaceSubrange(12..<16, with: $0) }
        return bytes
    }

    // Largest boundary <= key, for both the page directory and the data.
    private static func find(_ key: [UInt8], in data: Data, from start: Int, to end: Int) -> Int? {
        var low = 0, high = (end - start) / stride
        while low < high {
            let middle = (low + high) / 2, pos = start + middle * stride
            if key.lexicographicallyPrecedes(data[pos..<(pos + 16)]) {
                high = middle
            } else {
                low = middle + 1
            }
        }
        return low > 0 ? start + (low - 1) * stride : nil
    }

    private func decompress(_ range: Range<Int>) -> Data? {
        let key = NSNumber(value: range.lowerBound)
        if let cached = cache.object(forKey: key) { return cached as Data }
        let limit = 4096 * Self.stride
        var output = Data(count: limit + 1)
        let count = output.withUnsafeMutableBytes { dst in
            data.withUnsafeBytes { src in
                compression_decode_buffer(dst.baseAddress!.assumingMemoryBound(to: UInt8.self), dst.count,
                    src.baseAddress!.advanced(by: range.lowerBound).assumingMemoryBound(to: UInt8.self),
                    range.count, nil, COMPRESSION_LZMA)
            }
        }
        guard count > 0, count <= limit, count.isMultiple(of: Self.stride) else { return nil }
        output.count = count
        cache.setObject(output as NSData, forKey: key)
        return output
    }
}

private extension Data {
    func cityOffset(at i: Int) -> Int {
        (Int(self[i]) << 24) | (Int(self[i + 1]) << 16) | (Int(self[i + 2]) << 8) | Int(self[i + 3])
    }
}
