import XCTest
import SwiftUI
@testable import KiteHopSample

@MainActor
private final class TestOwner: OwnerAuthentication {
    let method: UnlockMethod
    var check: (() throws -> Void)?
    private(set) var invalidated = false

    init(_ method: UnlockMethod = .faceID) { self.method = method }

    func authenticate(reason: String) async throws {
        XCTAssertFalse(reason.isEmpty)
        guard let check else { XCTFail("Unexpected authentication"); throw CancellationError() }
        self.check = nil
        try check()
    }

    func invalidate() { invalidated = true }
}

final class AppLockTests: XCTestCase {
    @MainActor
    private func preferences(enabled: Bool = false) throws -> UserDefaults {
        let suite = "AppLockTests." + UUID().uuidString
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        addTeardownBlock { UserDefaults(suiteName: suite)?.removePersistentDomain(forName: suite) }
        if enabled { defaults.set(true, forKey: AppLock.preference) }
        return defaults
    }

    @MainActor
    private func verify(_ owner: TestOwner, allow: Bool = true, during: @escaping () -> Void = {},
                        start: () -> Void) async {
        let check = expectation(description: "Local verification")
        owner.check = {
            during()
            check.fulfill()
            if !allow { throw CancellationError() }
        }
        start()
        await fulfillment(of: [check], timeout: 3)
    }

    @MainActor
    func testOffByDefaultAndPreferenceChangesRequireFreshApproval() async throws {
        let defaults = try preferences()
        let first = TestOwner(), second = TestOwner(), third = TestOwner(), fourth = TestOwner()
        var contexts = [first, second, third, fourth].makeIterator()
        let lock = AppLock(defaults: defaults, makeContext: { contexts.next() ?? TestOwner() })
        lock.observe(.active)
        XCTAssertFalse(lock.enabled)
        XCTAssertFalse(lock.locked)
        await verify(first, allow: false) { lock.setEnabled(true) }
        XCTAssertFalse(lock.enabled)
        XCTAssertNotNil(lock.failure)
        XCTAssertNil(defaults.object(forKey: AppLock.preference))
        await verify(second) {
            lock.setEnabled(true)
            lock.setEnabled(true)
            XCTAssertFalse(lock.enabled)
        }
        XCTAssertTrue(defaults.bool(forKey: AppLock.preference))
        XCTAssertFalse(lock.locked)
        await verify(third, allow: false) { lock.setEnabled(false) }
        XCTAssertTrue(lock.enabled)
        XCTAssertTrue(defaults.bool(forKey: AppLock.preference))
        await verify(fourth) { lock.setEnabled(false) }
        XCTAssertFalse(defaults.bool(forKey: AppLock.preference))
        lock.observe(.background)
        lock.observe(.active)
        XCTAssertFalse(lock.locked)
        XCTAssertFalse(lock.checking)
    }

    @MainActor
    func testUnlockFailureRequiresTapAndSystemPromptsDoNotRelock() async throws {
        let first = TestOwner(), retry = TestOwner(), resumed = TestOwner()
        var contexts = [first, retry, resumed].makeIterator()
        let lock = AppLock(defaults: try preferences(enabled: true), makeContext: { contexts.next() ?? TestOwner() })
        XCTAssertTrue(lock.locked)
        lock.setEnabled(false)
        XCTAssertFalse(lock.checking)
        await verify(first, allow: false, during: { lock.observe(.inactive) }) { lock.observe(.active) }
        lock.observe(.active)
        XCTAssertTrue(lock.locked)
        XCTAssertNotNil(lock.failure)
        XCTAssertFalse(lock.checking)
        await verify(retry, during: { lock.observe(.inactive) }) { lock.unlock() }
        XCTAssertTrue(lock.locked)
        XCTAssertFalse(lock.checking)
        XCTAssertTrue(lock.awaitingActivation)
        lock.observe(.active)
        XCTAssertFalse(lock.locked)
        XCTAssertFalse(lock.awaitingActivation)
        for _ in 0..<3 {
            lock.observe(.inactive)
            lock.observe(.active)
            XCTAssertFalse(lock.locked)
            XCTAssertFalse(lock.checking)
        }
        lock.observe(.background)
        XCTAssertTrue(lock.locked)
        await verify(resumed) { lock.observe(.active) }
        XCTAssertFalse(lock.locked)
    }

    @MainActor
    func testLateSuccessAfterBackgroundCannotUnlockOrChangePreference() async throws {
        for required in [true, false] {
            let defaults = try preferences(enabled: required)
            let first = TestOwner(), next = TestOwner()
            var contexts = [first, next].makeIterator()
            let lock = AppLock(defaults: defaults, makeContext: { contexts.next() ?? TestOwner() })
            await verify(first, during: { lock.observe(.background) }) {
                lock.observe(.active)
                lock.setEnabled(!required)
            }
            XCTAssertTrue(first.invalidated)
            XCTAssertEqual(lock.enabled, required)
            XCTAssertEqual(defaults.bool(forKey: AppLock.preference), required)
            XCTAssertEqual(lock.locked, required)
            if required {
                await verify(next) { lock.observe(.active) }
                XCTAssertFalse(lock.locked)
            }
        }
    }

    @MainActor
    func testBackgroundDiscardsApprovalWaitingForActivation() async throws {
        let defaults = try preferences(enabled: true)
        let first = TestOwner(), disable = TestOwner(), resume = TestOwner()
        var contexts = [first, disable, resume].makeIterator()
        let lock = AppLock(defaults: defaults, makeContext: { contexts.next() ?? TestOwner() })
        await verify(first) { lock.observe(.active) }
        await verify(disable, during: { lock.observe(.inactive) }) { lock.setEnabled(false) }
        XCTAssertTrue(lock.enabled)
        XCTAssertTrue(lock.awaitingActivation)
        lock.observe(.background)
        XCTAssertFalse(lock.awaitingActivation)
        await verify(resume, allow: false) { lock.observe(.active) }
        XCTAssertTrue(lock.locked)
        XCTAssertTrue(defaults.bool(forKey: AppLock.preference))
    }

    @MainActor
    func testShareAndAppNeverShareAnUnlock() async throws {
        let defaults = try preferences()
        let host = TestOwner(.touchID), share = TestOwner(.passcode)
        let app = AppLock(defaults: defaults, makeContext: { host })
        let picker = AppLock(defaults: defaults, makeContext: { share })
        XCTAssertEqual(app.method, .touchID)
        XCTAssertEqual(picker.method, .passcode)
        app.observe(.active)
        picker.observe(.active)
        await verify(host) { app.setEnabled(true) }
        app.observe(.background)
        await verify(share) {
            picker.refreshPreference()
            XCTAssertTrue(picker.locked)
        }
        XCTAssertFalse(picker.locked)
        XCTAssertTrue(app.locked)
        XCTAssertTrue(AppLock(defaults: defaults, makeContext: { TestOwner() }).locked)
    }

    @MainActor
    func testSharePickerObservesCommittedAccessAndCancelsOnDismissal() async throws {
        let first = TestOwner(), second = TestOwner()
        var contexts = [first, second].makeIterator()
        let lock = AppLock(defaults: try preferences(enabled: true), makeContext: { contexts.next() ?? TestOwner() })
        var observed: [Bool] = []
        lock.onLockChange = { [weak lock] in
            if let lock { observed.append(lock.locked) }
        }
        await verify(first) { lock.observe(.active) }
        XCTAssertEqual(observed, [false])
        lock.observe(.background)
        XCTAssertEqual(observed, [false, true])
        lock.observe(.active)
        // Dismiss before the scheduled authentication task gets a turn.
        lock.observe(.background)
        XCTAssertTrue(second.invalidated)
        await Task.yield()
        XCTAssertTrue(lock.locked)
        XCTAssertFalse(lock.checking)
        XCTAssertNil(lock.failure)
        XCTAssertEqual(observed, [false, true, true])
    }

    @MainActor
    func testApprovedUnlockReleasesCoverOnNativeActivationBeforeSwiftUIUpdates() async throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let original = scene.keyWindow
        let host = UIWindow(windowScene: scene)
        let observer = ScenePrivacyCover.Observer()
        host.rootViewController = UIViewController()
        host.makeKeyAndVisible()
        host.addSubview(observer)
        defer {
            observer.detach()
            observer.removeFromSuperview()
            host.isHidden = true
            original?.makeKey()
        }
        let owner = TestOwner()
        let lock = AppLock(defaults: try preferences(enabled: true), makeContext: { owner })
        observer.appLock = lock
        let gate = try XCTUnwrap(observer.cover)
        await verify(owner, during: { observer.hideContent() }) { observer.showContent() }
        XCTAssertTrue(lock.locked)
        XCTAssertTrue(lock.awaitingActivation)
        XCTAssertFalse(lock.checking)
        XCTAssertTrue(observer.cover === gate)
        XCTAssertFalse(host.isUserInteractionEnabled)

        // Simulate the native scene becoming active before the next
        // SwiftUI update. No timer or later render may be needed.
        observer.showContent()
        XCTAssertFalse(lock.locked)
        XCTAssertFalse(lock.checking)
        XCTAssertFalse(lock.awaitingActivation)
        XCTAssertNil(observer.cover)
        XCTAssertTrue(gate.isHidden)
        XCTAssertTrue(host.isUserInteractionEnabled)
        XCTAssertFalse(host.accessibilityElementsHidden)
        observer.showContent()
        XCTAssertFalse(lock.locked)
    }

    @MainActor
    func testAttachmentToAnActiveSceneStartsOnceInEitherOrder() async throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let original = scene.keyWindow
        let host = UIWindow(windowScene: scene)
        host.rootViewController = UIViewController()
        host.makeKeyAndVisible()
        defer {
            host.isHidden = true
            original?.makeKey()
        }
        for viewFirst in [true, false] {
            let observer = ScenePrivacyCover.Observer()
            defer { observer.removeFromSuperview() }
            let owner = TestOwner()
            let lock = AppLock(defaults: try preferences(enabled: true), makeContext: { owner })
            await verify(owner) {
                if viewFirst { host.addSubview(observer) }
                observer.appLock = lock
                if !viewFirst { host.addSubview(observer) }
                XCTAssertTrue(lock.locked)
                XCTAssertNotNil(observer.cover)
            }
            XCTAssertFalse(lock.locked)
            XCTAssertNil(observer.cover)
            observer.showContent()
            XCTAssertFalse(lock.checking)
        }
    }

    @MainActor
    func testDetachedObserverCannotStartAuthenticationOnTheNextTurn() async throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let original = scene.keyWindow
        let host = UIWindow(windowScene: scene)
        let observer = ScenePrivacyCover.Observer()
        host.rootViewController = UIViewController()
        host.makeKeyAndVisible()
        host.addSubview(observer)
        defer {
            observer.removeFromSuperview()
            host.isHidden = true
            original?.makeKey()
        }
        var attempts = 0
        let lock = AppLock(defaults: try preferences(enabled: true), makeContext: {
            attempts += 1
            return TestOwner()
        })
        observer.appLock = lock
        XCTAssertNotNil(observer.cover)
        observer.detach()
        XCTAssertTrue(observer.window === host)
        // Drain the queued initial scene sync while UIKit still owns the view.
        await withCheckedContinuation { (done: CheckedContinuation<Void, Never>) in
            DispatchQueue.main.async { done.resume() }
        }
        lock.unlock()
        XCTAssertEqual(attempts, 0)
        XCTAssertTrue(lock.locked)
        XCTAssertNil(observer.cover)
    }

    @MainActor
    func testActivationAloneCannotDismissTheGateOrReplayAnApproval() async throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let original = scene.keyWindow
        let host = UIWindow(windowScene: scene)
        let observer = ScenePrivacyCover.Observer()
        host.rootViewController = UIViewController()
        host.makeKeyAndVisible()
        host.addSubview(observer)
        defer {
            observer.detach()
            observer.removeFromSuperview()
            host.isHidden = true
            original?.makeKey()
        }
        let first = TestOwner(), second = TestOwner()
        var contexts = [first, second].makeIterator()
        let lock = AppLock(defaults: try preferences(enabled: true), makeContext: { contexts.next() ?? TestOwner() })
        observer.appLock = lock
        await verify(first, during: {
            observer.hideContent()
            observer.showContent()
            XCTAssertTrue(lock.checking)
            XCTAssertTrue(lock.locked)
            XCTAssertNotNil(observer.cover)
            observer.hideContent()
        }) { observer.showContent() }
        XCTAssertTrue(lock.awaitingActivation)
        observer.backgrounded()
        XCTAssertFalse(lock.awaitingActivation)
        await verify(second, allow: false) {
            observer.showContent()
            observer.showContent()
        }
        XCTAssertTrue(lock.locked)
        XCTAssertNotNil(lock.failure)
        XCTAssertNotNil(observer.cover)
        XCTAssertFalse(host.isUserInteractionEnabled)
    }

    @MainActor
    func testInteractiveCoverBlocksUnderlyingWindowUntilVerified() async throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let original = scene.keyWindow
        let host = UIWindow(windowScene: scene)
        let observer = ScenePrivacyCover.Observer()
        host.rootViewController = UIViewController()
        host.makeKeyAndVisible()
        host.addSubview(observer)
        defer {
            observer.detach()
            observer.removeFromSuperview()
            host.isHidden = true
            original?.makeKey()
        }
        let owner = TestOwner()
        let lock = AppLock(defaults: try preferences(enabled: true), makeContext: { owner })
        observer.appLock = lock
        let gate = try XCTUnwrap(observer.cover)
        XCTAssertTrue(gate.isUserInteractionEnabled)
        XCTAssertGreaterThan(gate.windowLevel, .alert)
        XCTAssertTrue(host.accessibilityElementsHidden)
        XCTAssertFalse(host.isUserInteractionEnabled)
        observer.hideContent()
        observer.showContent()
        XCTAssertTrue(observer.cover === gate)
        await verify(owner) { lock.observe(.active) }
        XCTAssertNil(observer.cover)
        XCTAssertFalse(host.accessibilityElementsHidden)
        XCTAssertTrue(host.isUserInteractionEnabled)
        observer.hideContent()
        XCTAssertNotNil(observer.cover)
        XCTAssertFalse(lock.locked)
        observer.showContent()
        XCTAssertNil(observer.cover)
        observer.hideContent()
        let mask = try XCTUnwrap(observer.cover)
        lock.observe(.background)
        let locked = try XCTUnwrap(observer.cover)
        XCTAssertTrue(mask.isHidden)
        XCTAssertFalse(locked.isHidden)
        XCTAssertTrue(lock.locked)
        observer.removeFromSuperview()
        XCTAssertNil(observer.cover)
        XCTAssertTrue(locked.isHidden)
        XCTAssertFalse(host.accessibilityElementsHidden)
        XCTAssertTrue(host.isUserInteractionEnabled)
    }
}
