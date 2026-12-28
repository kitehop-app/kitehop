import Darwin
import Foundation

extension sockaddr_storage {
    init?(bonjour data: Data) {
        self.init()
        guard data.count <= MemoryLayout<Self>.size else { return nil }
        _ = withUnsafeMutableBytes(of: &self) { data.copyBytes(to: $0) }
        let length: Int
        switch Int32(ss_family) {
        case AF_INET: length = MemoryLayout<sockaddr_in>.size
        case AF_INET6: length = MemoryLayout<sockaddr_in6>.size
        default: return nil
        }
        guard data.count >= length, Int(ss_len) == length else { return nil }
    }
}

// The discovery bridge feeds *automatic* dial candidates to Go. Keep them on
// a directly attached multicast interface, like the desktop mDNS resolver.
// Explicit, user-entered destinations do not go through this filter.
struct LocalSubnet {
    let address: [UInt8]
    let mask: [UInt8]
    let index: UInt32

    init(address: [UInt8], mask: [UInt8], index: UInt32) {
        // Darwin may embed the interface index in bytes 2–3 of a local
        // link-local IPv6 address. Bonjour carries it in sin6_scope_id.
        var local = address
        if local.count == 16 && local[0] == 0xfe && local[1] & 0xc0 == 0x80 {
            local[2] = 0
            local[3] = 0
        }
        self.address = local
        self.mask = mask
        self.index = index
    }

    func contains(_ ip: [UInt8], scope: UInt32) -> Bool {
        guard ip.count == address.count, mask.count == ip.count, ip != address,
              mask.contains(where: { $0 != 0 }), scope == 0 || scope == index else { return false }
        switch ip.count {
        case 4:
            guard ip[0] > 0, ip[0] < 224, ip[0] != 127 else { return false }
        case 16:
            guard ip[0] != 0xff, !ip.prefix(12).allSatisfy({ $0 == 0 }),
                  !(ip.prefix(10).allSatisfy({ $0 == 0 }) && ip[10] == 255 && ip[11] == 255) else { return false }
            if ip[0] == 0xfe && ip[1] & 0xc0 == 0x80 && scope == 0 { return false }
        default:
            return false
        }
        return ip.indices.allSatisfy { ip[$0] & mask[$0] == address[$0] & mask[$0] }
    }

    static func current() -> [LocalSubnet] {
        var list: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&list) == 0, let list else { return [] }
        defer { freeifaddrs(list) }
        var result: [LocalSubnet] = []
        for node in sequence(first: list, next: { $0.pointee.ifa_next }) {
            let item = node.pointee
            let required = UInt32(IFF_UP | IFF_MULTICAST)
            guard item.ifa_flags & required == required,
                  item.ifa_flags & UInt32(IFF_LOOPBACK | IFF_POINTOPOINT) == 0,
                  let addr = item.ifa_addr, let mask = item.ifa_netmask else { continue }
            let name = String(cString: item.ifa_name)
            if ["awdl", "llw", "utun"].contains(where: name.hasPrefix) { continue }
            let family = Int32(addr.pointee.sa_family)
            guard family == AF_INET || family == AF_INET6 else { continue }
            let ipv6 = family == AF_INET6
            let local = bytes(addr, ipv6: ipv6)
            let prefix = bytes(mask, ipv6: ipv6)
            result.append(LocalSubnet(address: local, mask: prefix, index: if_nametoindex(item.ifa_name)))
        }
        return result
    }

    static func accepts(_ data: Data, on networks: [LocalSubnet]) -> Bool {
        guard var raw = sockaddr_storage(bonjour: data) else { return false }
        let ipv6 = Int32(raw.ss_family) == AF_INET6
        return withUnsafePointer(to: &raw) { ptr in
            let ip = ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { bytes($0, ipv6: ipv6) }
            let zone = ipv6 ? ptr.withMemoryRebound(to: sockaddr_in6.self, capacity: 1) { $0.pointee.sin6_scope_id } : 0
            // Multiple addresses (including IPv6 privacy addresses) can
            // share one prefix. None of those local addresses is a peer.
            guard !networks.contains(where: { $0.address == ip && (zone == 0 || $0.index == zone) }) else {
                return false
            }
            return networks.contains { $0.contains(ip, scope: zone) }
        }
    }

    // Darwin may omit trailing zero bytes in an interface netmask.
    private static func bytes(_ address: UnsafePointer<sockaddr>, ipv6: Bool) -> [UInt8] {
        let offset = ipv6 ? MemoryLayout<sockaddr_in6>.offset(of: \.sin6_addr)!
                          : MemoryLayout<sockaddr_in>.offset(of: \.sin_addr)!
        let count = ipv6 ? 16 : 4
        let raw = UnsafeRawBufferPointer(start: address, count: min(Int(address.pointee.sa_len), offset + count))
        return (offset..<(offset + count)).map { $0 < raw.count ? raw[$0] : 0 }
    }
}

extension LocalSubnet {
    static func addresses(port: Int) -> [String] {
        guard (1...65535).contains(port) else { return [] }
        return current().compactMap { net in
            let bytes = net.address
            if bytes.count == 4 {
                return bytes.map(String.init).joined(separator: ".") + ":\(port)"
            }
            // A link-local IPv6 scope is only meaningful on this device.
            guard bytes.count == 16, !(bytes[0] == 0xfe && bytes[1] & 0xc0 == 0x80) else { return nil }
            var address = [CChar](repeating: 0, count: Int(INET6_ADDRSTRLEN))
            guard inet_ntop(AF_INET6, bytes, &address, socklen_t(INET6_ADDRSTRLEN)) != nil else { return nil }
            return "[\(String(cString: address))]:\(port)"
        }
    }
}
