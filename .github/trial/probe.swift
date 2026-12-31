// Probe set|get|mic <account> <output file>
import AVFoundation
import Security
import ApplicationServices
let a = CommandLine.arguments
var out = ""
let base: [CFString: Any] = [kSecClass: kSecClassGenericPassword, kSecAttrService: "probe", kSecAttrAccount: a[2]]
SecKeychainSetUserInteractionAllowed(false)
switch a[1] {
case "set":
    var q = base
    q[kSecValueData] = "secret".data(using: .utf8)!
    out = "set \(SecItemAdd(q as CFDictionary, nil))"
case "get":
    var q = base
    q[kSecReturnData] = true
    var r: CFTypeRef?
    let s = SecItemCopyMatching(q as CFDictionary, &r)
    out = "get \(s) \((r as? Data).flatMap { String(data: $0, encoding: .utf8) } ?? "-")"
case "ax":
    out = "accessibility \(AXIsProcessTrusted())"
default:
    out = "mic \(AVCaptureDevice.authorizationStatus(for: .audio).rawValue)"  // 0 not asked, 2 denied, 3 allowed
}
print(BUILD, out)
try! "\(BUILD) \(out)\n".write(toFile: a[3], atomically: true, encoding: .utf8)
