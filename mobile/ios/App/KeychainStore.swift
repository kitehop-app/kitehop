import Core
import Foundation
import Security

// Called synchronously by the Go core from arbitrary threads. A locked or
// inaccessible keychain is a storage failure, never a missing identity.
final class KeychainStore: NSObject, CoreKeyStoreProtocol {
    private let lock = NSLock()
    private let service: String

    init(service: String = (Bundle.main.bundleIdentifier ?? "app.kitehop.mobile.sample") + ".device") {
        self.service = service
    }

    private func query(_ name: String) -> [CFString: Any] {
        [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: service,
            kSecAttrAccount: name,
            kSecAttrSynchronizable: false
        ]
    }

    func read(_ name: String?) -> String {
        guard let name, !name.isEmpty else { return "" }
        return lock.withLock {
            var search = query(name)
            search[kSecReturnData] = true
            search[kSecMatchLimit] = kSecMatchLimitOne
            var item: CFTypeRef?
            let status = SecItemCopyMatching(search as CFDictionary, &item)
            if status == errSecItemNotFound { return "missing" }
            guard status == errSecSuccess, let data = item as? Data else { return "" }
            return String(data: data, encoding: .utf8) ?? ""
        }
    }

    func write(_ name: String?, value: String?) -> Bool {
        guard let name, !name.isEmpty, let value, !value.isEmpty else { return false }
        return lock.withLock {
            var item = query(name)
            let fields: [CFString: Any] = [
                kSecValueData: Data(value.utf8),
                kSecAttrAccessible: kSecAttrAccessibleWhenUnlockedThisDeviceOnly
            ]
            let status = SecItemUpdate(item as CFDictionary, fields as CFDictionary)
            if status != errSecItemNotFound { return status == errSecSuccess }
            item.merge(fields) { _, new in new }
            return SecItemAdd(item as CFDictionary, nil) == errSecSuccess
        }
    }

    func remove(_ name: String?) -> Int64 {
        guard let name, !name.isEmpty else { return -1 }
        return lock.withLock {
            switch SecItemDelete(query(name) as CFDictionary) {
            case errSecSuccess: return 1
            case errSecItemNotFound: return 0
            default: return -1
            }
        }
    }
}
