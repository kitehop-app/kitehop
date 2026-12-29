import Foundation
import Darwin

// The browser expires service instances, while the local network can change
// before its removal callback arrives. A dropped address needs a new resolve.
struct BonjourAddresses {
    private var services: [String: [String: Data]] = [:]

    mutating func replace(_ service: String, port: Int, addresses: [Data]) {
        var resolved: [String: Data] = [:]
        for data in addresses.prefix(16) {
            if let endpoint = Bonjour.endpoint(address: data, port: port) {
                resolved[endpoint] = data
            }
        }
        services[service] = resolved
    }

    mutating func remove(_ service: String) { services.removeValue(forKey: service) }

    mutating func current(on networks: [LocalSubnet]) -> [String] {
        var unique: Set<String> = []
        for (name, records) in services {
            let visible = records.filter { LocalSubnet.accepts($0.value, on: networks) }
            if visible.count != records.count { services[name] = visible }
            unique.formUnion(visible.keys)
        }
        return Array(unique.sorted().prefix(511))
    }
}

// Browse and resolve on the main run loop without opening a probe connection.
// A discovered address is only a candidate. Only an explicit search or manual
// connection can start pairing, and the user must still confirm the code.
final class Bonjour: NSObject, NetServiceBrowserDelegate, NetServiceDelegate {
    private let type = "_kitehop._tcp."
    private var browser: NetServiceBrowser?
    private var publisher: NetService?
    private var services: [String: NetService] = [:]
    private var endpoints = BonjourAddresses()
    private var failed = false
    var changed: (([String], Bool) -> Void)?

    deinit {
        changed = nil
        stop()
    }

    func start(port: Int) {
        stop()
        guard (1...65535).contains(port) else { return }
        let name = UUID().uuidString.lowercased()
        let publisher = NetService(domain: "local.", type: type, name: name, port: Int32(port))
        self.publisher = publisher
        publisher.delegate = self
        let txt = NetService.data(fromTXTRecord: ["v": Data("1.0".utf8)])
        if publisher.setTXTRecord(txt) {
            publisher.publish()
        } else {
            failed = true
            refresh()
        }
        let browser = NetServiceBrowser()
        self.browser = browser
        browser.delegate = self
        browser.searchForServices(ofType: type, inDomain: "local.")
    }

    func stop() {
        browser?.delegate = nil
        browser?.stop()
        browser = nil
        publisher?.delegate = nil
        publisher?.stop()
        publisher = nil
        for service in services.values {
            service.delegate = nil
            service.stop()
        }
        services.removeAll()
        endpoints = BonjourAddresses()
        failed = false
        refresh()
    }

    func refresh() {
        let peers = services.isEmpty ? [] : endpoints.current(on: LocalSubnet.current())
        changed?(peers, failed)
    }

    func netServiceBrowser(_ browser: NetServiceBrowser, didFind service: NetService, moreComing: Bool) {
        guard self.browser === browser, service.name != publisher?.name,
              services[service.name] == nil, services.count < 128 else { return }
        services[service.name] = service
        service.delegate = self
        service.resolve(withTimeout: 8)
    }

    func netServiceBrowser(_ browser: NetServiceBrowser, didRemove service: NetService, moreComing: Bool) {
        guard self.browser === browser else { return }
        let removed = services.removeValue(forKey: service.name)
        removed?.delegate = nil
        removed?.stop()
        endpoints.remove(service.name)
        refresh()
    }

    func netServiceDidResolveAddress(_ sender: NetService) {
        guard services[sender.name] === sender else { return }
        if let txt = sender.txtRecordData(), NetService.dictionary(fromTXTRecord: txt)["v"] == Data("1.0".utf8) {
            endpoints.replace(sender.name, port: sender.port, addresses: sender.addresses ?? [])
        } else {
            endpoints.remove(sender.name)
        }
        refresh()
    }

    func netServiceBrowser(_ browser: NetServiceBrowser, didNotSearch errorDict: [String: NSNumber]) {
        guard self.browser === browser else { return }
        stop()
        failed = true
        refresh()
    }

    func netService(_ sender: NetService, didNotPublish errorDict: [String: NSNumber]) {
        guard publisher === sender else { return }
        failed = true
        refresh()
    }

    func netService(_ sender: NetService, didNotResolve errorDict: [String: NSNumber]) {
        guard services[sender.name] === sender else { return }
        sender.delegate = nil
        sender.stop()
        services.removeValue(forKey: sender.name)
        endpoints.remove(sender.name)
        refresh()
    }

    static func endpoint(address: Data, port: Int) -> String? {
        guard (1...65535).contains(port), var storage = sockaddr_storage(bonjour: address) else { return nil }
        let v6 = Int32(storage.ss_family) == AF_INET6
        let length = socklen_t(storage.ss_len)
        var name = [CChar](repeating: 0, count: Int(NI_MAXHOST))
        let status = withUnsafePointer(to: &storage) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                getnameinfo($0, length, &name, socklen_t(NI_MAXHOST), nil, 0, NI_NUMERICHOST)
            }
        }
        guard status == 0 else { return nil }
        let host = String(cString: name)
        guard host != "::1", host != "::", !host.hasPrefix("127."), host != "0.0.0.0" else { return nil }
        return v6 ? "[\(host)]:\(port)" : "\(host):\(port)"
    }
}
