// Release maintainer tool. This code is never built into either Vetra executable.
// Compile locally with xcrun swiftc -O scripts/sign-update.swift -o build/sign-update.
import CryptoKit
import Foundation
import Security

private let bundleID = "org.vetra.community"

private enum Failure: Error {
    case usage, keychain(OSStatus), missingKey, wrongKey, invalidBuild
}

private struct Trust: Codable {
    let repository: Int64
    let publicKey: String
}

private struct Manifest: Encodable {
    let version: String
    let size: Int
    let sha256: String
    let signature: String
}

private func key(for repository: Int64, create: Bool) throws -> Curve25519.Signing.PrivateKey {
    let item: [String: Any] = [
        kSecClass as String: kSecClassGenericPassword,
        kSecAttrService as String: bundleID + ".release-signing.ed25519",
        kSecAttrAccount as String: String(repository),
        kSecAttrSynchronizable as String: false
    ]
    var query = item
    query[kSecMatchLimit as String] = kSecMatchLimitOne
    query[kSecReturnData as String] = true
    var value: CFTypeRef?
    let status = SecItemCopyMatching(query as CFDictionary, &value)
    switch status {
    case errSecSuccess:
        guard let data = value as? Data else { throw Failure.missingKey }
        return try Curve25519.Signing.PrivateKey(rawRepresentation: data)
    case errSecItemNotFound:
        guard create else { throw Failure.missingKey }
        let fresh = Curve25519.Signing.PrivateKey()
        var record = item
        record[kSecAttrLabel as String] = "Vetra · Release signing (Ed25519)"
        record[kSecValueData as String] = fresh.rawRepresentation
        // Never overwrite, rotate or delete an existing signing identity.
        let result = SecItemAdd(record as CFDictionary, nil)
        guard result == errSecSuccess else { throw Failure.keychain(result) }
        return try key(for: repository, create: false)
    default:
        throw Failure.keychain(status)
    }
}

private func sign(trust: Trust) throws -> Manifest {
    let settings = try Data(contentsOf: URL(fileURLWithPath: "packaging/Info.plist"))
    guard let info = try PropertyListSerialization.propertyList(from: settings, format: nil) as? [String: Any],
          info["CFBundleIdentifier"] as? String == bundleID,
          let version = info["CFBundleShortVersionString"] as? String,
          version.range(of: #"^(0|[1-9][0-9]{0,5})(\.(0|[1-9][0-9]{0,5})){2}$"#,
                        options: .regularExpression) != nil,
          trust.repository > 0 else { throw Failure.invalidBuild }
    let file = URL(fileURLWithPath: "build/Vetra-\(version)-macOS-universal.zip")
    let archive = try Data(contentsOf: file)
    guard (1...96 * 1024 * 1024).contains(archive.count) else { throw Failure.invalidBuild }
    let digest = SHA256.hash(data: archive).map { String(format: "%02x", $0) }.joined()
    let signingKey = try key(for: trust.repository, create: false)
    let pub = signingKey.publicKey
    guard pub.rawRepresentation.base64EncodedString() == trust.publicKey else { throw Failure.wrongKey }
    let message = Data("Vetra update v1\n\(bundleID)\n\(trust.repository)\n\(version)\n\(archive.count)\n\(digest)\n".utf8)
    let signature = try signingKey.signature(for: message)
    guard pub.isValidSignature(signature, for: message) else { throw Failure.invalidBuild }
    return Manifest(version: version, size: archive.count, sha256: digest, signature: signature.base64EncodedString())
}

private func run() throws {
    let args = CommandLine.arguments
    let encoder = JSONEncoder()
    encoder.outputFormatting = [.sortedKeys, .withoutEscapingSlashes]
    let output: Data
    if args.count == 3, args[1] == "init", let repository = Int64(args[2]), repository > 0 {
        let pub = try key(for: repository, create: true).publicKey.rawRepresentation
        output = try encoder.encode(Trust(repository: repository, publicKey: pub.base64EncodedString()))
    } else if (2...3).contains(args.count), args[1] == "sign" {
        if args.count == 3, !FileManager.default.changeCurrentDirectoryPath(args[2]) {
            throw Failure.invalidBuild
        }
        let file = URL(fileURLWithPath: "internal/update/trust.json")
        let trust = try JSONDecoder().decode(Trust.self, from: Data(contentsOf: file))
        output = try encoder.encode(sign(trust: trust))
    } else {
        throw Failure.usage
    }
    print(String(decoding: output, as: UTF8.self))
}

do {
    try run()
} catch {
    let detail: String
    switch error {
    case Failure.usage: detail = "Usage: sign-update init <numeric repository ID> | sign-update sign [source-directory]"
    case Failure.keychain(let status): detail = "Keychain error (\(status)). Unlock the local login keychain."
    case Failure.missingKey: detail = "Signing identity is missing. Do not generate a replacement for an existing channel."
    case Failure.wrongKey: detail = "The key does not match the pinned public key."
    default: detail = "Could not read the verified build or sign its manifest."
    }
    FileHandle.standardError.write(Data((detail + "\n").utf8))
    exit(1)
}
