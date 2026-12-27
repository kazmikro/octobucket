import Foundation
import OctoKit
import OctoRPC

// swiftlint:disable line_length function_body_length type_body_length file_length
// A table of whole sentences: wrapping them would only hurt the reading of the table.

/// The texts of the backend's codes (like frontend/qml/BackendTexts.js): feature
/// ids, statuses and reasons of a profile (docs/rpc.md, Profiles), the texts of
/// the provider descriptors and the problem codes of errors and checks. Display
/// only: nothing here decides what is available or valid.
/// backend/internal/provider/builtin/texts_test.go checks that every code the
/// backend has gets a case here.
enum BackendTexts {
    static func featureName(_ id: String) -> String {
        switch id {
        case "buckets": return String(localized: "Buckets and objects", comment: "A capability")
        case "browse": return String(localized: "Browsing", comment: "A capability")
        case "transfers": return String(localized: "Uploads and downloads", comment: "A capability")
        case "serverCopy": return String(localized: "Copying and moving on the server", comment: "A capability")
        case "move": return String(localized: "Moving within the storage", comment: "A capability")
        case "replaceFiles": return String(localized: "Replacing existing files", comment: "A capability")
        case "deleteFolders": return String(localized: "Deleting folders with their contents", comment: "A capability")
        case "sync": return String(localized: "Synchronization", comment: "A capability")
        case "syncKeys": return String(localized: "Own keys (SSE-C) in sync jobs", comment: "A capability")
        case "versioning": return String(localized: "Versioning", comment: "A capability")
        case "deleteMarkers": return String(localized: "Delete markers", comment: "A capability")
        case "objectLock": return String(localized: "Object Lock", comment: "A capability")
        case "lifecycle": return String(localized: "Lifecycle", comment: "A capability")
        case "policies": return String(localized: "Bucket policies", comment: "A capability")
        case "keyGrants": return String(localized: "Access for keys", comment: "A capability")
        case "multipartUploads": return String(localized: "Unfinished uploads", comment: "A capability")
        case "storageClasses": return String(localized: "Storage classes", comment: "A capability")
        case "sseC": return String(localized: "Encryption with own keys (SSE-C)", comment: "A capability")
        default: return id
        }
    }

    static func statusText(_ status: String) -> String {
        switch status {
        case "supported": return String(localized: "Yes", comment: "Capability status")
        case "partial": return String(localized: "Partly", comment: "Capability status")
        case "disabled": return String(localized: "Off in the bucket settings", comment: "Capability status")
        case "unsupported": return String(localized: "No", comment: "Capability status")
        case "unknown": return String(localized: "Unknown", comment: "Capability status")
        default: return String(localized: "Unknown", comment: "Capability status")
        }
    }

    static func reason(_ code: String?, _ params: JSONValue? = nil) -> String? {
        guard let code else { return nil }
        switch code {
        case "probeNotImplemented": return String(localized: "the server answered NotImplemented", comment: "Capability note")
        case "sseCRefusedByServer": return String(localized: "the server refused a request with a customer key", comment: "Capability note")
        case "sseCBlockedByBucket":
            return String(
                localized: "the bucket's encryption settings block customer keys; allow SSE-C in its default encryption settings",
                comment: "Capability note")
        case "sseCBlockedByDefault":
            return String(
                localized: "blocked by default on new buckets; allow it in the bucket encryption settings", comment: "Capability note")
        case "sseCHttpsOnly": return String(localized: "only over HTTPS", comment: "Capability note")
        case "sseCEmptyPlain": return String(localized: "empty files and folders are stored unencrypted", comment: "Capability note")
        case "markersDoNotStack": return String(localized: "repeated deletes do not stack markers", comment: "Capability note")
        case "hideMarkers": return String(localized: "the provider calls them hide markers", comment: "Capability note")
        case "versioningAlwaysOn": return String(localized: "always on; cannot be suspended", comment: "Capability note")
        case "lockOutsideS3Api": return String(localized: "bucket locks are configured outside the S3 API", comment: "Capability note")
        case "lifecycleNoAbortIncomplete":
            return String(localized: "aborting incomplete uploads is not supported", comment: "Capability note")
        case "lifecycleRuleSubset": return String(localized: "a subset of rule types", comment: "Capability note")
        case "lifecycleExpirationAndAbortOnly": return String(localized: "expiration and aborting uploads", comment: "Capability note")
        case "lifecycleOutsideS3Api":
            return String(localized: "lifecycle rules are set outside the S3 API (web UI or native API)", comment: "Capability note")
        case "policyConditionSubset": return String(localized: "a subset of conditions", comment: "Capability note")
        case "policiesViaApiTokens": return String(localized: "access is managed with API tokens", comment: "Capability note")
        case "keyGrantsNotByKey": return String(localized: "bucket policies do not name access keys", comment: "Capability note")
        case "notInThisVersion":
            return String(localized: "not available for this kind of storage in this version", comment: "Capability note")
        case "notApplicable": return String(localized: "does not apply to this kind of storage", comment: "Capability note")
        case "moveNoReplace":
            return String(
                localized: "a move does not replace existing files: those are reported and stay where they are", comment: "Capability note")
        case "replaceRefused":
            return String(
                localized: "existing files are not written over: those are reported and stay as they are", comment: "Capability note")
        case "emptyFoldersOnly": return String(localized: "only empty folders can be deleted", comment: "Capability note")
        case "copyThroughClient":
            return String(localized: "copies pass through this computer: the server has no copy command", comment: "Capability note")
        case "keysForwardedOnRedirect":
            return String(
                localized:
                    "the job runner can forward customer keys on a redirect; use the file browser to copy, upload or download encrypted objects",
                comment: "Capability note")
        case "moveVersionedBucket":
            return String(
                localized:
                    "this bucket has or had versioning: a move would leave the history of each object behind; copy instead and delete the originals yourself",
                comment: "Capability note")
        case "moveNeedsConditionalDelete":
            return String(
                localized:
                    "the provider cannot delete the original only if it is still the object copied, so a move could delete newer data; copy instead and delete the originals yourself",
                comment: "Capability note")
        case "storageClassesSubset":
            let classes = strings(params?["classes"])
            if classes.isEmpty {
                return String(localized: "a subset of storage classes", comment: "Capability note")
            }
            let list = classes.joined(separator: ", ")
            return String(localized: "only \(list)", comment: "Capability note; the argument lists storage classes")
        default: return nil
        }
    }

    /// A text of a provider descriptor (`{key, text}`: name, hint, form labels,
    /// placeholders, section titles) by its key; proper names stay as they are,
    /// and a key of a newer backend shows the English text.
    static func providerText(_ t: TextRef) -> String {
        switch t.key {
        case "provider.aws.name": return t.text
        case "provider.b2.name": return t.text
        case "provider.r2.name": return t.text
        case "provider.hetzner.name": return t.text
        case "provider.hetzner.hint": return t.text
        case "provider.minio.name": return t.text
        case "provider.rustfs.name": return t.text
        case "provider.custom.name": return String(localized: "Other S3-compatible", comment: "A provider")
        case "provider.aws.hint": return String(localized: "All AWS regions", comment: "Provider hint")
        case "provider.r2.hint": return String(localized: "Account ID + API token", comment: "Provider hint")
        case "provider.b2.hint": return String(localized: "S3-compatible API", comment: "Provider hint")
        case "provider.minio.hint": return String(localized: "Self-hosted server", comment: "Provider hint")
        case "provider.rustfs.hint": return String(localized: "Self-hosted server", comment: "Provider hint")
        case "provider.custom.hint": return String(localized: "Any endpoint", comment: "Provider hint")
        case "field.s3.region": return String(localized: "Region", comment: "Field label")
        case "field.s3.endpoint": return String(localized: "Endpoint", comment: "Field label")
        case "field.s3.endpoint.derived": return String(localized: "Filled in from the region.")
        case "field.s3.endpoint.edit": return String(localized: "Edit the endpoint by hand", comment: "Button")
        case "field.s3.endpoint.sdkDefault": return String(localized: "Default for the region", comment: "Placeholder")
        case "section.s3.keys": return String(localized: "Access Keys", comment: "Section title")
        case "field.s3.accessKeyId": return String(localized: "Access Key ID", comment: "Field label")
        case "field.s3.secretAccessKey": return String(localized: "Secret Access Key", comment: "Field label")
        case "section.s3.advanced": return String(localized: "Advanced: session token, addressing, TLS", comment: "Checkbox")
        case "field.s3.sessionToken": return String(localized: "Session Token", comment: "Field label")
        case "field.s3.sessionToken.placeholder": return String(localized: "Only for temporary credentials", comment: "Placeholder")
        case "field.s3.sessionToken.clear": return String(localized: "Remove the stored session token", comment: "Checkbox")
        case "field.s3.pathStyle": return String(localized: "Path-style addressing (endpoint/bucket/key)", comment: "Checkbox")
        case "provider.hetzner.grant.project": return String(localized: "Project ID", comment: "Field label")
        case "provider.hetzner.grant.project.placeholder":
            return String(localized: "The number in the project's address in Hetzner Console", comment: "Placeholder")
        case "provider.hetzner.grant.accessKey": return String(localized: "Access Key", comment: "Field label")
        case "field.s3.caCert": return String(localized: "Custom CA (PEM)", comment: "Field label")
        case "field.s3.insecureTls": return String(localized: "Do not verify the TLS certificate", comment: "Checkbox")
        case "field.s3.insecureTls.warning":
            return String(
                localized:
                    "Anyone between you and the server could read or change your data. Prefer adding the server's CA certificate instead.")
        case "field.r2.accountId": return String(localized: "Account ID", comment: "Field label")
        case "field.r2.jurisdiction": return String(localized: "Jurisdiction", comment: "Field label")
        case "field.r2.endpoint.derived": return String(localized: "Filled in from the account ID.")
        case "provider.testdir.name": return String(localized: "Test folder", comment: "A provider")
        case "provider.testdir.hint": return String(localized: "A local folder (debug only)", comment: "Provider hint")
        case "field.testdir.root": return String(localized: "Folder", comment: "Field label")
        case "field.testdir.token": return String(localized: "Token (optional)", comment: "Field label")
        case "provider.testpaths.name": return String(localized: "Test folder with paths", comment: "A provider")
        case "provider.testpaths.hint":
            return String(localized: "A local folder to browse, transfer and sync (debug only)", comment: "Provider hint")
        case "field.testpaths.key": return String(localized: "Key (optional)", comment: "Field label")
        case "field.testpaths.key.fromFile": return String(localized: "From file…", comment: "Button")
        case "field.testpaths.key.clear": return String(localized: "Remove the stored key", comment: "Checkbox")
        case "provider.testtrust.name": return String(localized: "Test folder with an identity", comment: "A provider")
        case "provider.testtrust.hint":
            return String(localized: "A local folder whose identity is trusted on first use (debug only)", comment: "Provider hint")
        case "field.testtrust.hostKey": return String(localized: "Server identity", comment: "Field label")
        case "field.testtrust.hostKey.clear": return String(localized: "Forget the identity", comment: "Button")
        case "provider.testsignin.name": return String(localized: "Test folder with a sign-in", comment: "A provider")
        case "provider.testsignin.hint":
            return String(localized: "A local folder reached by signing in to a fake service (debug only)", comment: "Provider hint")
        case "field.testsignin.account": return String(localized: "Account", comment: "Field label")
        case "field.testsignin.account.action": return String(localized: "Sign In…", comment: "Button")
        case "provider.ftpserver.name": return String(localized: "FTP server", comment: "A provider")
        case "provider.ftpserver.hint": return String(localized: "FTP or FTPS", comment: "Provider hint")
        case "field.ftp.host": return String(localized: "Server", comment: "Field label")
        case "field.ftp.tls": return String(localized: "Encryption", comment: "Field label")
        case "choice.ftp.tls.explicit": return String(localized: "TLS after connecting (explicit FTPS)", comment: "An encryption choice")
        case "choice.ftp.tls.implicit": return String(localized: "TLS from the start (implicit FTPS)", comment: "An encryption choice")
        case "choice.ftp.tls.none":
            return String(localized: "None (plain FTP, password sent in the clear)", comment: "An encryption choice")
        case "field.ftp.port": return String(localized: "Port", comment: "Field label")
        case "field.ftp.user": return String(localized: "User", comment: "Field label")
        case "field.ftp.password": return String(localized: "Password", comment: "Field label")
        case "field.ftp.root": return String(localized: "Folder on the server", comment: "Field label")
        case "field.ftp.caCert": return String(localized: "CA certificate (PEM, optional)", comment: "Field label")
        case "field.ftp.insecureTls": return String(localized: "Do not verify the TLS certificate (insecure)", comment: "Checkbox")
        case "provider.sftpserver.name": return String(localized: "SFTP server", comment: "A provider")
        case "provider.sftpserver.hint": return String(localized: "Files over SSH", comment: "Provider hint")
        case "field.sftp.host": return String(localized: "Server", comment: "Field label")
        case "field.sftp.port": return String(localized: "Port", comment: "Field label")
        case "field.sftp.user": return String(localized: "User", comment: "Field label")
        case "field.sftp.password": return String(localized: "Password", comment: "Field label")
        case "field.sftp.password.clear": return String(localized: "Remove the stored password", comment: "Checkbox")
        case "field.sftp.privateKey": return String(localized: "Private key", comment: "Field label")
        case "field.sftp.privateKey.fromFile": return String(localized: "From file…", comment: "Button")
        case "field.sftp.privateKey.clear": return String(localized: "Remove the stored key", comment: "Checkbox")
        case "field.sftp.passphrase": return String(localized: "Passphrase of the key", comment: "Field label")
        case "field.sftp.passphrase.clear": return String(localized: "Remove the stored passphrase", comment: "Checkbox")
        case "field.sftp.root": return String(localized: "Folder on the server", comment: "Field label")
        case "field.sftp.hostKey": return String(localized: "Host key", comment: "Field label")
        case "field.sftp.hostKey.clear": return String(localized: "Forget the host key", comment: "Button")
        default: return t.text
        }
    }

    /// A problem code: the detail of an error, or the reason of the check
    /// methods (bucket.checkName, job.validate, …), with the values its text
    /// shows. nil for a code of a newer backend.
    static func detail(_ code: String, _ params: JSONValue? = nil) -> String? {
        let p = params ?? .object([:])
        func str(_ key: String) -> String? { p[key]?.string }
        func int(_ key: String) -> Int? { p[key]?.int }
        var range: (min: Int, max: Int)? {
            guard let lo = int("min"), let hi = int("max") else { return nil }
            return (lo, hi)
        }
        switch code {
        case "appLocked": return String(localized: "Octobucket is locked. Unlock it to continue.")
        case "unlockDenied": return String(localized: "You were not authenticated: the check was canceled or the password was wrong.")
        case "unlockInProgress": return String(localized: "The system is already asking for your password. Answer that dialog.")
        case "lockUnavailable":
            if let r = str("reason"), !r.isEmpty {
                return lockReason(r)
            }
            return String(localized: "The system cannot ask for your password: no authentication dialog is running in this session.")
        case "lockAvailable":
            return String(localized: "The system can check your password: unlock Octobucket instead of turning the lock off.")
        case "lockNotEnabled": return String(localized: "The application lock is turned off.")
        case "lockIdleMinutes":
            let max = int("max") ?? 0
            return String(localized: "Enter from 1 to \(max) minutes, or 0 to not lock when idle.")
        case "sseCBlocked":
            return String(
                localized:
                    "The bucket refuses SSE-C: its encryption settings block customer-provided keys. Allow SSE-C in the default encryption settings of the bucket."
            )
        case "kindNotS3": return String(localized: "This connection is not to S3 storage.")
        case "featureUnsupported":
            if let f = str("feature"), !f.isEmpty {
                let name = featureName(f)
                return String(localized: "This connection does not support: \(name).")
            }
            return String(localized: "This connection does not support this.")
        case "bucketNotFound": return String(localized: "The bucket does not exist.")
        case "bucketExists":
            return String(
                localized: "A bucket with this name already exists in this account. It was not created again; choose another name.")
        case "bucketLockUnconfirmed":
            return String(
                localized:
                    "The provider answered that the bucket was created, but does not show Object Lock enabled on it: a bucket with this name may already have existed in this account. Do not rely on Object Lock for it; check its settings."
            )
        case "bucketNotEmpty":
            return String(
                localized:
                    "The bucket was not deleted: it is not empty. Objects may have been written into it meanwhile, or the provider still lists objects it has just deleted."
            )
        case "bucketBusy":
            return String(
                localized: "The bucket was not deleted: the provider reports another operation on it in progress. Try again in a moment.")
        case "bucketGoneUnconfirmed":
            return String(
                localized:
                    "The provider answered that the bucket does not exist, but did not confirm it: the bucket and its data may still be there. Refresh the bucket list in a few minutes and check before trying again."
            )
        case "writeUnconfirmed":
            return String(
                localized:
                    "The storage accepted the write, but did not confirm that the object now there is the one written with your encryption key. The object may exist: check it before writing it again."
            )
        case "bucketEmptying":
            if let since = str("since"), !since.isEmpty {
                let sinceDay = day(since)
                return String(
                    localized:
                        "The provider has been emptying this bucket since \(sinceDay) and would delete anything written into it, so nothing is written there. Stop the emptying first (Bucket Settings → Lifecycle)."
                )
            }
            return String(
                localized:
                    "The provider is emptying this bucket and would delete anything written into it, so nothing is written there. Stop the emptying first (Bucket Settings → Lifecycle)."
            )
        case "bucketWritesActive":
            var what: [String] = []
            if let n = int("uploads"), n > 0 {
                what.append(inflected(AttributedString(localized: "^[\(n) upload](inflect: true)")))
            }
            if let n = int("copies"), n > 0 {
                what.append(inflected(AttributedString(localized: "^[\(n) copy](inflect: true)")))
            }
            for name in strings(p["jobs"]) {
                what.append(String(localized: "the job “\(name)”", comment: "The argument is a job name"))
            }
            if what.isEmpty {
                return String(
                    localized:
                        "The emptying was not scheduled: this application is still writing into the bucket, and the provider would delete it. Wait until that has finished, or cancel it, then try again."
                )
            }
            let list = what.joined(separator: ", ")
            return String(
                localized:
                    "The emptying was not scheduled: this application is still writing into the bucket (\(list)), and the provider would delete it. Wait until that has finished, or cancel it, then try again.",
                comment: "The argument lists what writes, e.g. 2 uploads, the job “nightly”")
        case "bucketEmptyingUnchecked":
            if let r = str("reason"), !r.isEmpty {
                return String(
                    localized: "Could not check whether the provider is emptying this bucket, so nothing was written: \(r). Try again.")
            }
            return String(localized: "Could not check whether the provider is emptying this bucket, so nothing was written. Try again.")

        case "connectionNameRequired": return String(localized: "Enter a name.")
        case "warningUnacknowledged":
            if let w = str("warning"), !w.isEmpty {
                let warning = connectionWarning(w)
                return String(
                    localized: "Not saved: confirm first that you want to save the connection like this. \(warning)",
                    comment: "The argument says what the settings expose")
            }
            return String(localized: "Not saved: confirm the warning first.")
        case "connectionSecretsLeft":
            return String(
                localized:
                    "The connection was removed, but its credentials could not be deleted from the system keyring. Remove them there by hand if needed."
            )
        case "providerUnknown": return String(localized: "Choose a provider.")
        case "endpointRequired": return String(localized: "Enter the endpoint.")
        case "endpointNotHttp": return String(localized: "Enter an http:// or https:// URL.")
        case "endpointNotDerived":
            return String(localized: "No endpoint can be made from these values. Check them, or enter the endpoint by hand.")
        case "regionInvalid":
            return String(
                localized:
                    "The region becomes part of the server address: use only lower-case letters, digits and hyphens, as in eu-central-1.")
        case "hostLabelInvalid":
            return String(localized: "This value becomes part of the server address: use only lower-case letters, digits and hyphens.")
        case "accountIdInvalid": return String(localized: "An account ID is 32 characters: digits 0–9 and letters a–f.")
        case "accessKeyIdRequired": return String(localized: "Enter the access key ID.")
        case "secretAccessKeyRequired": return String(localized: "Enter the secret access key.")
        case "fieldRequired": return String(localized: "Enter a value.")
        case "choiceUnknown": return String(localized: "Choose one of the offered values.")
        case "caCertInvalid": return String(localized: "The CA certificate is not a valid PEM certificate.")
        case "rootRequired": return String(localized: "Choose a folder.")
        case "rootNotAbsolute": return String(localized: "Enter an absolute path.")
        case "rootNotFound": return String(localized: "The folder does not exist.")
        case "rootNotDirectory": return String(localized: "This is not a folder.")
        case "rootParentFolder": return String(localized: "The folder of the connection must not contain \"..\".")
        case "folderLinked":
            return String(
                localized:
                    "This folder or a folder in it may be a link to another folder: the server shows links as folders, so nothing was deleted or copied through it."
            )
        case "testKeyNotPem": return String(localized: "The key is not PEM text.")
        case "fileNotReadable":
            if let path = str("path"), !path.isEmpty {
                return String(localized: "Cannot read the file \(path).")
            }
            return String(localized: "Cannot read the file.")
        case "fileTooLarge":
            if let max = int("max") {
                let size = Int64(max).formatted(.byteCount(style: .memory))
                return String(localized: "The file is larger than \(size).")
            }
            return String(localized: "The file is too large.")
        case "fileEmpty": return String(localized: "The file is empty.")
        case "identityUnknown":
            return String(
                localized:
                    "The server presented an identity this connection does not trust yet. Compare its fingerprint with the one the server's administrator gives you; to trust it, test the connection in its settings."
            )
        case "identityChanged":
            if let pinned = str("pinned"), !pinned.isEmpty, let presented = str("presented"), !presented.isEmpty {
                return String(
                    localized:
                        "The server presented another identity than the trusted one (trusted: \(pinned), presented: \(presented)). Someone may be intercepting the connection. If the server really changed, forget the trusted identity in the connection settings and test the connection again."
                )
            }
            return String(
                localized: "The server presented another identity than the trusted one. Someone may be intercepting the connection.")
        case "pinInvalid": return String(localized: "The trusted identity cannot be read. Forget it and test the connection again.")
        case "signInRequired": return String(localized: "Sign in to the service.")
        case "signInStale":
            return String(localized: "The sign-in is no longer valid (it expired, or the application was restarted). Sign in again.")
        case "signInDenied": return String(localized: "Access was refused on the page of the service.")
        case "signInTimedOut": return String(localized: "The sign-in was not finished in time. Sign in again.")
        case "signInFailed":
            if let m = str("message"), !m.isEmpty {
                return String(localized: "The service refused the sign-in: \(m)")
            }
            return String(localized: "The service refused the sign-in.")
        case "signInExpired":
            return String(localized: "The service no longer accepts the sign-in of this connection. Edit the connection and sign in again.")
        case "folderNameEmpty": return String(localized: "Enter a folder name.")
        case "folderNameSlash": return String(localized: "A folder name cannot contain \"/\". Create the folders one at a time.")
        case "folderNameUnsupported":
            return String(
                localized:
                    "This storage cannot keep this name as it is: avoid \".\" and \"..\" as names, backslashes on servers with paths, and control characters."
            )
        case "keyListEmpty": return String(localized: "Enter at least one key.")
        case "keyListTooMany":
            let max = int("max") ?? 0
            return String(localized: "A list can hold at most \(max) lines.")
        case "keyListBarePrefix":
            return String(localized: "A line of \"*\" alone would be the whole bucket: put the start of the keys before the star.")
        case "hostRequired": return String(localized: "Enter the server.")
        case "hostInvalid":
            return String(localized: "Enter a host name or IP address, without a scheme such as sftp:// and without a port or path.")
        case "portInvalid":
            if let r = range {
                return String(localized: "Enter a port from \(r.min) to \(r.max).")
            }
            return String(localized: "Enter a valid port number.")
        case "tlsModeUnknown": return String(localized: "Choose an encryption from the list.")
        case "userRequired": return String(localized: "Enter the user.")
        case "passwordOrKeyRequired": return String(localized: "Enter a password or a private key.")
        case "privateKeyInvalid": return String(localized: "This is not a private key in a format SSH reads (OpenSSH or PEM).")
        case "passphraseRequired": return String(localized: "The private key is encrypted: enter its passphrase.")
        case "passphraseWrong": return String(localized: "The passphrase does not decrypt the private key.")

        case "capExceeded":
            return String(
                localized:
                    "The account has reached a daily cap of the storage provider (downloads or requests), so the request was refused. Raise the cap in the account settings of the provider (Caps & Alerts) or wait until it resets."
            )
        case "keyNotForS3":
            return String(
                localized:
                    "The storage does not take this key ID for its S3 API. A master key does not work there: create an application key and enter its key ID and secret."
            )
        case "MissingNamespaceHeader":
            return String(
                localized:
                    "Names ending in -<account ID>-<region>-an belong to the account's own namespace, and this one was not accepted as such. Check that the account ID and region in the name are those of this connection."
            )

        case "bucketNameLength":
            if let r = range {
                return String(localized: "\(r.min) to \(r.max) characters.")
            }
            return String(localized: "The name is too short or too long.")
        case "bucketNameChars":
            return String(localized: "Lowercase letters, digits, dots and hyphens; start and end with a letter or digit.")
        case "bucketNameAdjacent": return String(localized: "Dots and hyphens cannot be next to each other.")
        case "bucketNameIp": return String(localized: "Must not look like an IP address.")
        case "bucketNameReserved": return String(localized: "The provider reserves names that begin or end like this.")

        case "ruleIdRequired": return String(localized: "A rule needs an ID.")
        case "ruleIdTooLong":
            if let max = int("max") {
                return String(localized: "The rule ID is longer than \(max) characters.")
            }
            return String(localized: "The rule ID is too long.")
        case "ruleIdDuplicate": return String(localized: "Two rules have the same ID.")
        case "ruleNegativeDays": return String(localized: "Numbers of days and versions cannot be negative.")
        case "ruleTooManyDays": return String(localized: "More days than the provider allows.")
        case "ruleTooManyNewerVersions": return String(localized: "More versions to keep than the provider allows.")
        case "ruleExpirationWithMarkers":
            return String(localized: "Deleting objects and removing delete markers cannot be combined in one rule.")
        case "ruleNewerNeedsNoncurrent":
            return String(localized: "Keeping the newest old versions needs a number of days after which old versions are deleted.")
        case "ruleAbortWithTags": return String(localized: "Aborting unfinished uploads cannot be limited to tags.")
        case "ruleNoAction": return String(localized: "Choose at least one action.")
        case "ruleInvalidTags": return String(localized: "Enter one key=value per line, with a nonempty, unique key.")
        case "ruleTagsUnsupported": return String(localized: "This provider cannot limit lifecycle rules to tags.")
        case "ruleNoncurrentUnsupported": return String(localized: "This provider keeps no old versions or delete markers.")
        case "ruleAbortUnsupported": return String(localized: "This provider cannot abort unfinished uploads.")
        case "versioningCannotSuspend": return String(localized: "This provider cannot suspend versioning.")

        case "policyEmpty": return String(localized: "Enter a policy.")
        case "policyJsonSyntax":
            if let line = int("line") {
                return String(localized: "The policy is not valid JSON: check line \(line).")
            }
            return String(localized: "The policy is not valid JSON.")
        case "policyNotObject": return String(localized: "A policy is a JSON object: { … }.")
        case "policyTrailingData": return String(localized: "There is more text after the end of the policy.")
        case "policyNoStatement": return String(localized: "The policy needs a \"Statement\".")
        case "policyStatementEmpty": return String(localized: "The \"Statement\" list is empty: add at least one statement.")
        case "policyStatementType": return String(localized: "\"Statement\" must be an object or a list of objects.")
        case "policyRejected":
            if let m = str("message"), !m.isEmpty {
                return String(localized: "The server rejected the policy: \(m)")
            }
            return String(localized: "The server rejected the policy.")
        case "keyGrantFieldRequired": return String(localized: "Fill in this field.")
        case "keyGrantFieldFormat": return String(localized: "This is not a value of this field: check what you copied.")
        case "keyGrantLevelUnknown": return String(localized: "Choose an access level.")
        case "policyRisksUnconfirmed":
            return String(localized: "Not saved: what this policy does was not confirmed for this text. Check the warnings and save again.")
        case "policyLockout":
            let (statement, who, actions) = policyRisk(p)
            return String(
                localized:
                    "Statement “\(statement)” denies \(who) changing or removing this policy (\(actions)). If that includes you, you cannot undo it here: on AWS only the account's root user can then remove the policy.",
                comment: "Arguments: statement, who, actions")
        case "policyMayLockout":
            let (statement, who, actions) = policyRisk(p)
            return String(
                localized:
                    "Statement “\(statement)” may deny \(who) changing or removing this policy (\(actions)), depending on its condition. Where it applies to you, you cannot undo it here: on AWS only the account's root user can then remove the policy.",
                comment: "Arguments: statement, who, actions")
        case "policyDeniesEveryone":
            let (statement, who, actions) = policyRisk(p)
            return String(
                localized: "Statement “\(statement)” denies \(who) these actions on this bucket: \(actions).",
                comment: "Arguments: statement, who, actions")
        case "policyMayDenyEveryone":
            let (statement, who, actions) = policyRisk(p)
            return String(
                localized: "Statement “\(statement)” may deny \(who) these actions on this bucket, depending on its condition: \(actions).",
                comment: "Arguments: statement, who, actions")
        case "policyPublic":
            let (statement, who, actions) = policyRisk(p)
            let resources = policyResources(strings(p["resources"]))
            return String(
                localized: "Statement “\(statement)” lets \(who) do this without signing in: \(actions) on \(resources).",
                comment: "Arguments: statement, who, actions, resources")
        case "policyMayBePublic":
            let (statement, who, actions) = policyRisk(p)
            let resources = policyResources(strings(p["resources"]))
            return String(
                localized:
                    "Statement “\(statement)” may let \(who) do this without signing in, depending on its condition: \(actions) on \(resources).",
                comment: "Arguments: statement, who, actions, resources")

        case "lifecycleChanged":
            return String(
                localized:
                    "Not saved: the lifecycle rules were not loaded, or they changed on the server since. Reload them and make your changes again."
            )
        case "policyChanged":
            return String(
                localized:
                    "Not saved: the bucket policy was not loaded, or it changed on the server since. Reload it and make your changes again."
            )
        case "abortPlanChanged":
            if let n = int("count") {
                return String(
                    localized:
                        "Nothing was aborted: the unfinished uploads changed since the confirmation, and \(n) would be aborted now. Check and confirm again."
                )
            }
            return String(localized: "Nothing was aborted: the unfinished uploads changed since the confirmation. Check and confirm again.")

        case "notDeleted": return String(localized: "The object is not deleted any more: there is nothing to restore.")
        case "noVersions": return String(localized: "No version of the object is left, only delete markers: it cannot be restored.")

        case "governanceRetention": return String(localized: "This version is protected by GOVERNANCE retention.")
        case "complianceRetention":
            return String(localized: "This version is protected by COMPLIANCE retention: nobody can delete it before the retention date.")
        case "legalHold": return String(localized: "This version is under legal hold.")
        case "lockStateUnknown":
            if let m = str("message") {
                let why = str("reason") ?? ""
                return String(localized: "The storage refused: \(m). Whether Object Lock protects this version could not be read: \(why).")
            }
            return String(localized: "The storage refused, and whether Object Lock protects this version could not be read.")
        case "retentionModeUnknown": return String(localized: "Choose one of the offered retention modes.")
        case "retentionPeriodRequired": return String(localized: "Enter how long to retain: a number of days or years greater than zero.")
        case "retentionNotFuture": return String(localized: "The retention date must be in the future.")
        case "retentionTooLong":
            if let n = int("maxYears") {
                return inflected(AttributedString(localized: "Retention cannot exceed ^[\(n) year](inflect: true)."))
            }
            return String(localized: "The retention is longer than the provider allows.")
        case "retentionTooManyDays":
            if let n = int("max") {
                return inflected(AttributedString(localized: "The default retention cannot exceed ^[\(n) day](inflect: true)."))
            }
            return String(localized: "The default retention is longer than the provider allows.")
        case "retentionTooManyYears":
            if let n = int("max") {
                return inflected(AttributedString(localized: "The default retention cannot exceed ^[\(n) year](inflect: true)."))
            }
            return String(localized: "The default retention is longer than the provider allows.")
        case "retentionCannotShorten": return String(localized: "This retention cannot be shortened by anyone. It can only be extended.")
        case "retentionCannotChangeMode": return String(localized: "This retention cannot be changed to another mode or removed by anyone.")
        case "retentionNeedsBypass":
            return String(localized: "Shortening or removing this retention needs the bypass of governance retention.")
        case "retentionNeedsConfirmation": return String(localized: "Nobody can undo this retention: confirm it first.")
        case "retentionConfirmationMismatch":
            return String(
                localized:
                    "Not saved: the retention is not the one you confirmed (it was changed, or confirmed too long ago). Check the date and confirm again."
            )

        case "jobNameRequired": return String(localized: "Enter a name.")
        case "jobMode": return String(localized: "Choose to synchronize, copy or move.")
        case "jobEndpointType": return String(localized: "Choose a folder or a bucket.")
        case "jobPathNotAbsolute": return String(localized: "Choose a folder.")
        case "jobPathNotDirectory": return String(localized: "This is a file, or a file stands where the folder would be. Choose a folder.")
        case "jobConnectionNotFound": return String(localized: "The connection no longer exists.")
        case "jobBucketRequired": return String(localized: "Choose a bucket.")
        case "jobPathOutside": return String(localized: "The path leaves the connection's folder (it contains \"..\").")
        case "jobPrefixUnsupported":
            return String(
                localized:
                    "This path cannot be used as it is: remove the leading slash, empty parts (//), \".\" or \"..\" parts and control characters."
            )
        case "jobSyncUnsupported": return String(localized: "This provider cannot be synchronized.")
        case "jobBothLocal": return String(localized: "One side must be a bucket.")
        case "jobSame": return String(localized: "Source and destination are the same.")
        case "jobOverlap":
            return String(localized: "Source and destination overlap. Choose another bucket or folders that are not inside each other.")
        case "jobTransfers":
            if let r = range {
                return String(localized: "From \(r.min) to \(r.max) parallel transfers.")
            }
            return String(localized: "The number of parallel transfers is out of range.")
        case "jobRetries":
            if let r = range {
                return String(localized: "From \(r.min) to \(r.max) retries.")
            }
            return String(localized: "The number of retries is out of range.")
        case "jobBandwidth":
            if let r = range {
                return String(localized: "The bandwidth limit must be from \(r.min) to \(r.max) MB/s.")
            }
            return String(localized: "The bandwidth limit is out of range.")
        case "jobSourceNotFound": return String(localized: "The source folder does not exist.")
        case "jobMaxDelete":
            if let r = range {
                return String(localized: "The delete threshold must be from \(r.min) to \(r.max).")
            }
            return String(localized: "The delete threshold is out of range.")
        case "jobActive": return String(localized: "The job is already running.")
        case "jobNoDryRun": return String(localized: "Run a dry run first: a sync can delete files.")
        case "jobDryRunStale": return String(localized: "The dry run is outdated. Run it again: a sync can delete files.")
        case "jobTooManyDeletes":
            return String(
                localized: "The sync would delete more files than its threshold allows. Confirm the number of deletions to start it.")
        case "jobSourceEmpty":
            return String(
                localized:
                    "The source has no files, so the sync would delete every file it covers in the destination. An unmounted disk or network share looks exactly like an empty folder. Check the source, then confirm the number of deletions to start it."
            )
        case "jobMostDeleted":
            return String(
                localized:
                    "The sync would delete more than half of the files it covers in the destination. Confirm the number of deletions to start it."
            )
        case "jobMaxDeleteReached":
            return String(localized: "Stopped: more files would have been deleted than the dry run showed. Run the dry run again.")
        case "jobKeyNotFound": return String(localized: "The chosen encryption key no longer exists. Choose another one.")
        case "jobSseCUnsafeRedirect":
            return String(
                localized:
                    "The job runner can forward customer keys on a redirect. Use the file browser to copy, upload or download encrypted objects."
            )
        case "jobKeyUnsupported":
            return String(
                localized: "This side cannot use an encryption key: the provider has no customer keys (SSE-C), or it is a local folder.")
        case "jobDestKeyRequired":
            return String(localized: "The destination bucket encrypts new files with a key by default. Choose the key to write with.")
        case "jobChecksumWithKey":
            return String(localized: "Checksums cannot be compared for files encrypted with a key. Turn off the checksum comparison.")
        case "jobFilterPattern":
            if let n = int("maxStars") {
                // The brackets are escaped: the string is Markdown.
                return inflected(
                    AttributedString(
                        localized:
                            "A filter pattern is invalid: check the brackets \\[ \\] and braces { }, and use at most ^[\(n) star](inflect: true) in a row."
                    ))
            }
            return String(localized: "A filter pattern is invalid: check the brackets [ ] and braces { }.")
        case "jobFilterDirPattern":
            return String(localized: "A pattern cannot end with \"/\". To match everything in a folder, write \"folder/**\".")
        case "jobFilterTooMany":
            if let max = int("max") {
                return String(localized: "At most \(max) patterns per list.")
            }
            return String(localized: "Too many patterns in a list.")
        case "jobFilterSize": return String(localized: "File sizes cannot be negative, and the minimum size cannot exceed the maximum.")
        case "jobFilterAge": return String(localized: "File ages cannot be negative, and the minimum age cannot exceed the maximum.")
        case "jobDeleteExcludedMode": return String(localized: "Only a sync can delete excluded files from the destination.")
        case "jobSourceKeys":
            return String(
                localized:
                    "Some source files cannot be read with the chosen source key: they are encrypted with another key, with none, or need a key. Choose the right key, or limit the job to a folder whose files share one key."
            )
        case "jobDestEncrypted":
            return String(
                localized:
                    "Files in the destination are encrypted with a key, and the job would write without one. Choose the destination key.")
        case "jobDestKeys":
            return String(
                localized:
                    "Files in the destination are encrypted with another key: the job would leave the bucket with mixed keys. Copy into an empty bucket, or into one under the same key."
            )
        case "jobCustomerKeyObjects":
            if let n = int("count"), let example = str("example") {
                // The example is a key: in the Markdown of an inflected string
                // its "*", "_" and brackets would be taken as formatting.
                let files = inflected(
                    AttributedString(
                        localized: "^[\(n) file](inflect: true) in this folder ^[is](agreeWithArgument: 1)",
                        comment: "Starts “… known to be encrypted with a customer key (SSE-C), …”"))
                return String(
                    localized:
                        "\(files) known to be encrypted with a customer key (SSE-C), for example “\(example)”. Jobs cannot read or write such files on this storage. If they were deleted or rewritten without a key, open the folder in the browser and run Check Whole Folder… → Check every object to update what the app knows. Otherwise choose another folder, or copy the files with the file browser."
                )
            }
            return String(
                localized:
                    "Files in this folder are known to be encrypted with a customer key (SSE-C), and jobs cannot read or write such files on this storage. If they were deleted or rewritten without a key, open the folder in the browser and run Check Whole Folder… → Check every object to update what the app knows. Otherwise choose another folder, or copy the files with the file browser."
            )
        case "jobVerifyFailed": return String(localized: "Some written files cannot be read with the destination key.")
        case "jobKeyInUse": return String(localized: "A sync job reads or writes with this key. Change the job first.")
        case "keyInUse":
            return String(
                localized:
                    "The key was not deleted: a running or queued transfer, copy or other operation uses it, and what it writes would become unreadable. Wait until it ends or stop it, then delete the key."
            )

        case "keyNameRequired": return String(localized: "Enter a name.")
        case "keyNameTaken": return String(localized: "A key with this name already exists.")
        case "keyMaterialRequired": return String(localized: "Enter the key or choose a key file.")
        case "keyMaterialEncoding": return String(localized: "This is neither base64 nor hex.")
        case "keyMaterialLength":
            if let bits = int("bits"), let wantBits = int("wantBits") {
                let format = str("format") ?? ""
                return String(
                    localized:
                        "Exactly \(wantBits) bits are needed, but \(bits) were recognized (\(format)). The key was probably not copied whole.",
                    comment: "Arguments: bits needed, bits recognized, encoding")
            }
            return String(localized: "The key has the wrong length. It was probably not copied whole.")
        case "keyDuplicate":
            if let name = str("name") {
                let fp = fingerprint(str("fingerprint") ?? "")
                return String(
                    localized: "This key is already in the vault as “\(name)” (fingerprint \(fp)). There is no need to import it again.")
            }
            return String(localized: "This key is already in the vault. There is no need to import it again.")
        case "keyKnownObjects":
            if int("objects") == 0, let places = int("places"), places > 0 {
                return inflected(
                    AttributedString(
                        localized:
                            "The key was not deleted: objects in ^[\(places) bucket](inflect: true) were encrypted with it, and older versions of them may still need it. Check and confirm again."
                    ))
            }
            if let n = int("objects") {
                return inflected(
                    AttributedString(
                        localized:
                            "The key was not deleted: ^[\(n) known object](inflect: true) ^[is](agreeWithArgument: 1) encrypted with it and would become unreadable. Check the number and confirm again."
                    ))
            }
            return String(localized: "The key was not deleted: known objects are encrypted with it and would become unreadable.")

        case "folderNotEmpty":
            return String(
                localized: "This storage deletes only empty folders, and a selected folder is not empty. Delete what is in it first.")

        case "copyNothing": return String(localized: "Nothing is selected.")
        case "copySameFolder": return String(localized: "The objects are already in this folder.")
        case "copyIntoItself": return String(localized: "A folder cannot be copied into itself.")
        case "copyUnsupported": return String(localized: "This connection cannot copy objects.")
        case "copyOverlap":
            return String(localized: "Some objects would be copied onto other selected objects. Copy them in separate steps.")
        case "copyDestLeadingSlash":
            return String(
                localized:
                    "Type the folder without the leading “/”: it is counted from the root already. A folder whose name really begins with “/” can be chosen in the list instead."
            )
        case "copyDestEmptyElement":
            return String(
                localized: "The folder has an empty name between two slashes (“//”). Type each folder name once, separated by a single “/”."
            )
        case "copyDestDotElement":
            return String(localized: "The folder cannot contain “.” or “..” as a name. Type the path from the root without them.")
        case "copyMoveUnsupported":
            return String(
                localized:
                    "This provider cannot move objects safely: it cannot delete an original only if it is still the object copied. Copy the objects instead and delete the originals yourself."
            )
        case "copyMoveVersioned":
            return String(
                localized:
                    "Objects cannot be moved out of a bucket that has or had versioning: deleting an original would leave its history behind. Copy the objects instead."
            )
        case "copyKeyNotPath":
            return String(
                localized:
                    "Not copied: the name of this object is not a valid file path (it has an empty, “.” or “..” part), so the file would get another name. Rename the object first."
            )
        case "copySourceChanged":
            return String(localized: "Not copied: the original changed while it was being copied. Nothing was written; copy it again.")
        case "copyTempNoSpace":
            return String(
                localized:
                    "Not copied: there is no room for the object in the temporary folder of this computer. Free some disk space and copy it again."
            )

        case "nothingToUpload": return String(localized: "Nothing was uploaded: there is no file to upload in it.")
        case "uploadBatchCollision":
            let key = str("key") ?? ""
            let paths = strings(p["paths"]).joined(separator: ", ")
            return String(
                localized:
                    "Not uploaded: these files and folders would all be stored as “\(key)”, one over the other: \(paths). Upload them one at a time, or rename them first.",
                comment: "Arguments: a key, a list of local paths")
        case "localFileChanged":
            return String(
                localized:
                    "Not uploaded: the file changed after the upload was planned (it was replaced or now leads elsewhere). Check it and upload it again."
            )
        case "nothingToDownload":
            return String(localized: "Nothing was downloaded: no object in the folder can be stored under its name here.")
        default: return nil
        }
    }

    /// Who a statement of a policy risk applies to.
    static func policyPrincipal(_ code: String?) -> String {
        switch code {
        case "everyone": return String(localized: "everyone, including anonymous users", comment: "Who a policy statement applies to")
        case "everyoneExcept":
            return String(localized: "everyone except the principals it names", comment: "Who a policy statement applies to")
        default:
            return String(
                localized: "the principals it names (possibly the keys of this connection)", comment: "Who a policy statement applies to")
        }
    }

    static func policyResources(_ list: [String]) -> String {
        list.isEmpty ? String(localized: "everything", comment: "Policy resources") : list.joined(separator: ", ")
    }

    /// A warning of the settings of a connection (provider.resolve,
    /// connection.test, connection.profile); "" for a code of a newer backend.
    static func connectionWarning(_ code: String) -> String {
        switch code {
        case "plainHttp":
            return String(
                localized:
                    "This endpoint uses plain HTTP: the access key ID, a session token, the signed requests (which can be replayed) and all your data travel unencrypted, readable and changeable by anyone on the way. Use https:// unless the server is on a network you trust."
            )
        case "insecureTls":
            return String(
                localized: "The server's certificate is not verified: anyone between you and the server could read or change your data.")
        case "insecureTlsCustomerKeys":
            return String(
                localized:
                    "Your own encryption keys (SSE-C) travel with the requests to this server, whose identity is not verified: whoever intercepts the connection gets the keys."
            )
        default: return ""
        }
    }

    /// The entries of an upload skipped for the reason code (skippedCounts of
    /// transfer.upload).
    static func uploadSkipped(_ code: String, _ n: Int) -> String? {
        switch code {
        case "symlink":
            return inflected(AttributedString(localized: "^[\(n) symbolic link](inflect: true) (links inside a folder are not followed)"))
        case "special":
            return inflected(
                AttributedString(
                    localized:
                        "^[\(n) special file](inflect: true) (^[socket](agreeWithArgument: 1), ^[pipe](agreeWithArgument: 1) or ^[device](agreeWithArgument: 1))"
                ))
        case "emptyFolder":
            return inflected(AttributedString(localized: "^[\(n) empty folder](inflect: true) (no object is made for empty folders)"))
        default: return nil
        }
    }

    static func uploadSkipReason(_ code: String) -> String {
        switch code {
        case "symlink": return String(localized: "symbolic link", comment: "Why not uploaded")
        case "special": return String(localized: "special file", comment: "Why not uploaded")
        case "emptyFolder": return String(localized: "empty folder", comment: "Why not uploaded")
        default: return code
        }
    }

    /// The objects of a folder download skipped for the reason code
    /// (skippedCounts of transfer.downloadFolder).
    static func downloadSkipped(_ code: String, _ n: Int) -> String? {
        switch code {
        case "badKey":
            return inflected(
                AttributedString(
                    localized:
                        "^[\(n) object](inflect: true) whose ^[key](agreeWithArgument: 1) ^[has](agreeWithArgument: 1) an empty, “.” or “..” part"
                ))
        case "badName":
            return inflected(
                AttributedString(localized: "^[\(n) object](inflect: true) whose ^[name](agreeWithArgument: 1) this system cannot store"))
        case "fileFolderClash":
            return inflected(AttributedString(localized: "^[\(n) object](inflect: true) named like a folder in the same place"))
        case "caseClash":
            return inflected(
                AttributedString(
                    localized:
                        "^[\(n) object](inflect: true) whose ^[name](agreeWithArgument: 1) ^[differs](agreeWithArgument: 1) from other names only in case"
                ))
        default: return nil
        }
    }

    static func downloadSkipReason(_ code: String) -> String {
        switch code {
        case "badKey": return String(localized: "the key names no file", comment: "Why not downloaded")
        case "badName": return String(localized: "name not allowed here", comment: "Why not downloaded")
        case "fileFolderClash": return String(localized: "a folder has the same name", comment: "Why not downloaded")
        case "caseClash": return String(localized: "differs from another name only in case", comment: "Why not downloaded")
        default: return code
        }
    }

    /// The entries of the source a job leaves out for the reason code
    /// (skipped.counts of a run or a dry run).
    static func jobSkipped(_ code: String, _ n: Int) -> String? {
        switch code {
        case "symlink": return inflected(AttributedString(localized: "^[\(n) symbolic link](inflect: true) (links are not followed)"))
        case "special":
            return inflected(
                AttributedString(
                    localized:
                        "^[\(n) special file](inflect: true) (^[socket](agreeWithArgument: 1), ^[pipe](agreeWithArgument: 1) or ^[device](agreeWithArgument: 1))"
                ))
        default: return nil
        }
    }

    static func jobSkipReason(_ code: String) -> String {
        switch code {
        case "symlink": return String(localized: "symbolic link", comment: "Why not copied")
        case "special": return String(localized: "special file", comment: "Why not copied")
        default: return code
        }
    }

    /// What keeps a version from being deleted: the deleteBlocked code of
    /// object.getRetention ("" for none), with the retain-until date.
    static func versionLock(_ code: String, until: Date?) -> String {
        let date = until?.formatted(date: .numeric, time: .shortened)
        switch code {
        case "governanceRetention":
            let d = date ?? ""
            return String(localized: "GOVERNANCE until \(d): deleting it earlier needs the bypass permission.")
        case "complianceRetention":
            let d = date ?? ""
            return String(localized: "COMPLIANCE until \(d): nobody can delete it before then.")
        case "legalHold": return String(localized: "Legal hold: it cannot be deleted until the hold is removed.")
        case "":
            if let date {
                return String(localized: "Not protected: the retention ended on \(date). It can be deleted.")
            }
            return String(localized: "Not protected: it can be deleted.")
        default: return code
        }
    }

    /// The keys object.restore skipped for one reason code.
    static func restoreSkipped(_ code: String, _ n: Int) -> String? {
        switch code {
        case "notDeleted": return inflected(AttributedString(localized: "^[\(n) was](inflect: true) no longer deleted."))
        case "noVersions": return String(localized: "\(n) cannot be restored: no versions are left.")
        default: return nil
        }
    }

    /// A warning of bucket.scheduleEmpty: a part of the emptying the provider
    /// did not take over, or that what it stored is unknown.
    static func emptyWarning(_ code: String) -> String {
        switch code {
        case "current":
            return String(
                localized:
                    "The provider did not accept deleting current objects, so nothing is deleted automatically. Use “Delete everything now” instead."
            )
        case "versions":
            return String(localized: "The provider does not delete old versions by rule, so the bucket will not become empty on its own.")
        case "markers":
            return String(
                localized: "Leftover delete markers are not removed by rule; “Delete everything now” clears them quickly at the end.")
        case "uploads":
            return String(
                localized:
                    "This provider does not abort unfinished uploads by rule; if any are left, “Delete everything now” removes them quickly at the end."
            )
        case "unconfirmed":
            return String(
                localized:
                    "The provider accepted the emptying rules but did not show them when they were read back, so it is not confirmed what it stored. Some providers apply lifecycle rules with a delay: check Bucket Settings → Lifecycle in a few minutes before relying on it."
            )
        default: return code
        }
    }

    static func policyTemplateName(_ id: String) -> String? {
        switch id {
        case "publicRead": return String(localized: "Public read for “public/”", comment: "Menu item")
        case "denyHttp": return String(localized: "Deny unencrypted (HTTP) access", comment: "Menu item")
        case "requireSseC": return String(localized: "Refuse uploads without an SSE-C key", comment: "Menu item")
        default: return nil
        }
    }

    /// An access level of a key grant (keyGrants params levels); nil for a
    /// level of a newer backend.
    static func keyGrantLevelName(_ level: String) -> String? {
        switch level {
        case "read": return String(localized: "Read only", comment: "Access level")
        case "readWrite": return String(localized: "Read and write", comment: "Access level")
        default: return nil
        }
    }

    /// Why the application lock or one of its triggers cannot be used here
    /// (reason of lock.profile).
    static func lockReason(_ code: String) -> String? {
        switch code {
        case "lockServiceUnavailable":
            return String(
                localized:
                    "The system service that checks your password (polkit) cannot be reached. In a Flatpak the lock is not available.")
        case "lockNotInstalled":
            return String(
                localized:
                    "The system does not know how to unlock Octobucket: its polkit policy is not installed. Install Octobucket from a package, or ask your administrator."
            )
        case "lockScreenWatchUnavailable": return String(localized: "The screen lock of the desktop cannot be watched here.")
        default: return nil
        }
    }

    static func startupFailure(_ code: String) -> String {
        switch code {
        case "alreadyRunning":
            return String(
                localized:
                    "Octobucket is already running. Switch to its window: two copies working with the same settings would overwrite each other's connections, keys and jobs."
            )
        case "agentBusy":
            return String(
                localized:
                    "An agent (octod mcp) is working with your storages right now, without this window. Open Octobucket again when it has finished, or end the agent's session."
            )
        default: return String(localized: "The Octobucket backend refused to start (\(code)).")
        }
    }

    static func errorText(_ e: RPCError) -> String {
        if let d = e.detail, let text = detail(d, e.params) {
            return text
        }
        switch e.kind {
        case RPCError.Kind.backendUnavailable:
            return String(localized: "The backend is not running.")
        case RPCError.Kind.backendCrashed:
            return String(localized: "The backend stopped unexpectedly.")
        case RPCError.Kind.accessDenied:
            return String(
                localized:
                    "The storage refused access (\(e.message)). What this key may do here is set by the bucket policy and the key's own permissions.",
                comment: "The argument is the storage's answer")
        case RPCError.Kind.appLocked:
            return String(localized: "Octobucket is locked.")
        case "network":
            return String(localized: "The storage cannot be reached. Check the network and the address of the connection.")
        case "tls":
            return String(localized: "The secure connection to the storage failed.")
        case "auth":
            return String(localized: "The storage did not accept the credentials of the connection.")
        case RPCError.Kind.keyRequired:
            return String(localized: "The object is encrypted with a customer key (SSE-C).")
        case RPCError.Kind.keyMismatch:
            return String(localized: "The customer key does not fit this object.")
        default:
            return e.message
        }
    }

    static func failure(_ f: BackendProcess.Failure) -> String {
        switch f {
        case .notFound:
            String(localized: "The Octobucket backend (octod) was not found. Reinstall Octobucket.")
        case .launch(let why):
            String(localized: "The Octobucket backend could not be started: \(why)")
        case .protocolMismatch:
            String(localized: "The Octobucket backend is of another version than the app. Reinstall Octobucket.")
        case .crashedTooOften:
            String(localized: "The Octobucket backend keeps stopping.")
        case .startup(let code):
            startupFailure(code)
        }
    }

    private static func policyRisk(_ p: JSONValue) -> (statement: String, who: String, actions: String) {
        (
            p["statement"]?.string ?? "", policyPrincipal(p["principal"]?.string),
            strings(p["actions"]).joined(separator: ", ")
        )
    }

    /// The text of an `AttributedString(localized:)` whose `inflect` and
    /// `agreeWithArgument` spans make the words agree with a count.
    private static func inflected(_ s: AttributedString) -> String {
        String(s.characters)
    }

    private static func strings(_ v: JSONValue?) -> [String] {
        guard case .array(let a)? = v else { return [] }
        return a.compactMap(\.string)
    }

    /// A "YYYY-MM-DD" day in the locale's short format; noon UTC keeps the day
    /// the same in every time zone.
    private static func day(_ ymd: String) -> String {
        guard let d = ISO8601DateFormatter().date(from: ymd + "T12:00:00Z") else { return ymd }
        return d.formatted(date: .numeric, time: .omitted)
    }

    private static func fingerprint(_ hex: String) -> String {
        var out = ""
        for (i, c) in hex.uppercased().enumerated() {
            if i > 0 && i % 4 == 0 { out.append(" ") }
            out.append(c)
        }
        return out
    }
}
// swiftlint:enable line_length function_body_length type_body_length file_length
