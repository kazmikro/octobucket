// SPDX-License-Identifier: Apache-2.0
// Texts for what the backend sends as codes rather than prose: feature ids,
// statuses and reasons of a profile (docs/rpc.md, Profiles), the texts of the
// provider descriptors and the problem codes of errors and checks. Display
// only: nothing here decides what is available or valid.
// Not a .pragma library: i18n comes from the importing component's context.
// backend/internal/provider/builtin/texts_test.go checks that every code the
// backend has gets a case here.
.import "Format.js" as Format

function featureName(id) {
    switch (id) {
    case "buckets": return i18nc("@item capability", "Buckets and objects")
    case "browse": return i18nc("@item capability", "Browsing")
    case "transfers": return i18nc("@item capability", "Uploads and downloads")
    case "serverCopy": return i18nc("@item capability", "Copying and moving on the server")
    case "move": return i18nc("@item capability", "Moving within the storage")
    case "replaceFiles": return i18nc("@item capability", "Replacing existing files")
    case "deleteFolders": return i18nc("@item capability", "Deleting folders with their contents")
    case "sync": return i18nc("@item capability", "Synchronization")
    case "syncKeys": return i18nc("@item capability", "Own keys (SSE-C) in sync jobs")
    case "versioning": return i18nc("@item capability", "Versioning")
    case "deleteMarkers": return i18nc("@item capability", "Delete markers")
    case "objectLock": return i18nc("@item capability", "Object Lock")
    case "lifecycle": return i18nc("@item capability", "Lifecycle")
    case "policies": return i18nc("@item capability", "Bucket policies")
    case "keyGrants": return i18nc("@item capability", "Access for keys")
    case "multipartUploads": return i18nc("@item capability", "Unfinished uploads")
    case "storageClasses": return i18nc("@item capability", "Storage classes")
    case "sseC": return i18nc("@item capability", "Encryption with own keys (SSE-C)")
    }
    return id
}

function statusText(status) {
    switch (status) {
    case "supported": return i18nc("@info capability status", "Yes")
    case "partial": return i18nc("@info capability status", "Partly")
    case "disabled": return i18nc("@info capability status", "Off in the bucket settings")
    case "unsupported": return i18nc("@info capability status", "No")
    case "unknown": return i18nc("@info capability status", "Unknown")
    }
    return i18nc("@info capability status", "Unknown")
}

// reason returns "" for no reason and for a code of a newer backend.
function reason(code, params) {
    switch (code) {
    case "probeNotImplemented": return i18nc("@info capability note", "the server answered NotImplemented")
    case "sseCRefusedByServer": return i18nc("@info capability note", "the server refused a request with a customer key")
    case "sseCBlockedByBucket": return i18nc("@info capability note", "the bucket's encryption settings block customer keys; allow SSE-C in its default encryption settings")
    case "sseCBlockedByDefault": return i18nc("@info capability note", "blocked by default on new buckets; allow it in the bucket encryption settings")
    case "sseCHttpsOnly": return i18nc("@info capability note", "only over HTTPS")
    case "sseCEmptyPlain": return i18nc("@info capability note", "empty files and folders are stored unencrypted")
    case "markersDoNotStack": return i18nc("@info capability note", "repeated deletes do not stack markers")
    case "hideMarkers": return i18nc("@info capability note", "the provider calls them hide markers")
    case "versioningAlwaysOn": return i18nc("@info capability note", "always on; cannot be suspended")
    case "lockOutsideS3Api": return i18nc("@info capability note", "bucket locks are configured outside the S3 API")
    case "lifecycleNoAbortIncomplete": return i18nc("@info capability note", "aborting incomplete uploads is not supported")
    case "lifecycleRuleSubset": return i18nc("@info capability note", "a subset of rule types")
    case "lifecycleExpirationAndAbortOnly": return i18nc("@info capability note", "expiration and aborting uploads")
    case "lifecycleOutsideS3Api": return i18nc("@info capability note", "lifecycle rules are set outside the S3 API (web UI or native API)")
    case "policyConditionSubset": return i18nc("@info capability note", "a subset of conditions")
    case "policiesViaApiTokens": return i18nc("@info capability note", "access is managed with API tokens")
    case "keyGrantsNotByKey": return i18nc("@info capability note", "bucket policies do not name access keys")
    case "notInThisVersion": return i18nc("@info capability note", "not available for this kind of storage in this version")
    case "notApplicable": return i18nc("@info capability note", "does not apply to this kind of storage")
    case "moveNoReplace": return i18nc("@info capability note", "a move does not replace existing files: those are reported and stay where they are")
    case "replaceRefused": return i18nc("@info capability note", "existing files are not written over: those are reported and stay as they are")
    case "emptyFoldersOnly": return i18nc("@info capability note", "only empty folders can be deleted")
    case "copyThroughClient": return i18nc("@info capability note", "copies pass through this computer: the server has no copy command")
    case "keysForwardedOnRedirect": return i18nc("@info capability note", "the job runner can forward customer keys on a redirect; use the file browser to copy, upload or download encrypted objects")
    case "moveVersionedBucket": return i18nc("@info capability note", "this bucket has or had versioning: a move would leave the history of each object behind; copy instead and delete the originals yourself")
    case "moveNeedsConditionalDelete": return i18nc("@info capability note", "the provider cannot delete the original only if it is still the object copied, so a move could delete newer data; copy instead and delete the originals yourself")
    case "storageClassesSubset": {
        const classes = params && params.classes ? params.classes : []
        return classes.length > 0 ? i18nc("@info capability note, %1 = storage classes", "only %1", classes.join(", "))
                                  : i18nc("@info capability note", "a subset of storage classes")
    }
    }
    return ""
}

// providerText translates a text of a provider descriptor ({key, text}:
// name, hint, form labels, placeholders, hints, section titles) by its key;
// proper names (and texts without a key: region names) stay as they are, and
// a key of a newer backend shows the English text.
function providerText(t) {
    if (!t)
        return ""
    switch (t.key) {
    case "provider.aws.name":
    case "provider.b2.name":
    case "provider.r2.name":
    case "provider.hetzner.name":
    case "provider.hetzner.hint":
    case "provider.minio.name":
    case "provider.rustfs.name":
        return t.text
    case "provider.custom.name": return i18nc("@item provider", "Other S3-compatible")
    case "provider.aws.hint": return i18nc("@info provider hint", "All AWS regions")
    case "provider.r2.hint": return i18nc("@info provider hint", "Account ID + API token")
    case "provider.b2.hint": return i18nc("@info provider hint", "S3-compatible API")
    case "provider.minio.hint":
    case "provider.rustfs.hint": return i18nc("@info provider hint", "Self-hosted server")
    case "provider.custom.hint": return i18nc("@info provider hint", "Any endpoint")
    case "field.s3.region": return i18nc("@label:listbox", "Region")
    case "field.s3.endpoint": return i18nc("@label:textbox", "Endpoint")
    case "field.s3.endpoint.derived": return i18n("Filled in from the region.")
    case "field.s3.endpoint.edit": return i18nc("@action:button", "Edit the endpoint by hand")
    case "field.s3.endpoint.sdkDefault": return i18nc("@info:placeholder", "Default for the region")
    case "section.s3.keys": return i18nc("@title:group", "Access Keys")
    case "field.s3.accessKeyId": return i18nc("@label:textbox", "Access Key ID")
    case "field.s3.secretAccessKey": return i18nc("@label:textbox", "Secret Access Key")
    case "section.s3.advanced": return i18nc("@option:check", "Advanced: session token, addressing, TLS")
    case "field.s3.sessionToken": return i18nc("@label:textbox", "Session Token")
    case "field.s3.sessionToken.placeholder": return i18nc("@info:placeholder", "Only for temporary credentials")
    case "field.s3.sessionToken.clear": return i18nc("@option:check", "Remove the stored session token")
    case "field.s3.pathStyle": return i18nc("@option:check", "Path-style addressing (endpoint/bucket/key)")
    case "provider.hetzner.grant.project": return i18nc("@label:textbox", "Project ID")
    case "provider.hetzner.grant.project.placeholder": return i18nc("@info:placeholder", "The number in the project's address in Hetzner Console")
    case "provider.hetzner.grant.accessKey": return i18nc("@label:textbox", "Access Key")
    case "field.s3.caCert": return i18nc("@label:textbox", "Custom CA (PEM)")
    case "field.s3.insecureTls": return i18nc("@option:check", "Do not verify the TLS certificate")
    case "field.s3.insecureTls.warning": return i18n("Anyone between you and the server could read or change your data. Prefer adding the server's CA certificate instead.")
    case "field.r2.accountId": return i18nc("@label:textbox", "Account ID")
    case "field.r2.jurisdiction": return i18nc("@label:listbox", "Jurisdiction")
    case "field.r2.endpoint.derived": return i18n("Filled in from the account ID.")
    case "provider.testdir.name": return i18nc("@item provider", "Test folder")
    case "provider.testdir.hint": return i18nc("@info provider hint", "A local folder (debug only)")
    case "field.testdir.root": return i18nc("@label:textbox", "Folder")
    case "field.testdir.token": return i18nc("@label:textbox", "Token (optional)")
    case "provider.testpaths.name": return i18nc("@item provider", "Test folder with paths")
    case "provider.testpaths.hint": return i18nc("@info provider hint", "A local folder to browse, transfer and sync (debug only)")
    case "field.testpaths.key": return i18nc("@label:textbox", "Key (optional)")
    case "field.testpaths.key.fromFile": return i18nc("@action:button", "From file…")
    case "field.testpaths.key.clear": return i18nc("@option:check", "Remove the stored key")
    case "provider.testtrust.name": return i18nc("@item provider", "Test folder with an identity")
    case "provider.testtrust.hint": return i18nc("@info provider hint", "A local folder whose identity is trusted on first use (debug only)")
    case "field.testtrust.hostKey": return i18nc("@label", "Server identity")
    case "field.testtrust.hostKey.clear": return i18nc("@action:button", "Forget the identity")
    case "provider.testsignin.name": return i18nc("@item provider", "Test folder with a sign-in")
    case "provider.testsignin.hint": return i18nc("@info provider hint", "A local folder reached by signing in to a fake service (debug only)")
    case "field.testsignin.account": return i18nc("@label", "Account")
    case "field.testsignin.account.action": return i18nc("@action:button", "Sign In…")
    case "provider.ftpserver.name": return i18nc("@item provider", "FTP server")
    case "provider.ftpserver.hint": return i18nc("@info provider hint", "FTP or FTPS")
    case "field.ftp.host": return i18nc("@label:textbox", "Server")
    case "field.ftp.tls": return i18nc("@label:listbox", "Encryption")
    case "choice.ftp.tls.explicit": return i18nc("@item:inlistbox encryption", "TLS after connecting (explicit FTPS)")
    case "choice.ftp.tls.implicit": return i18nc("@item:inlistbox encryption", "TLS from the start (implicit FTPS)")
    case "choice.ftp.tls.none": return i18nc("@item:inlistbox encryption", "None (plain FTP, password sent in the clear)")
    case "field.ftp.port": return i18nc("@label:spinbox", "Port")
    case "field.ftp.user": return i18nc("@label:textbox", "User")
    case "field.ftp.password": return i18nc("@label:textbox", "Password")
    case "field.ftp.root": return i18nc("@label:textbox", "Folder on the server")
    case "field.ftp.caCert": return i18nc("@label:textbox", "CA certificate (PEM, optional)")
    case "field.ftp.insecureTls": return i18nc("@option:check", "Do not verify the TLS certificate (insecure)")
    case "provider.sftpserver.name": return i18nc("@item provider", "SFTP server")
    case "provider.sftpserver.hint": return i18nc("@info provider hint", "Files over SSH")
    case "field.sftp.host": return i18nc("@label:textbox", "Server")
    case "field.sftp.port": return i18nc("@label:spinbox", "Port")
    case "field.sftp.user": return i18nc("@label:textbox", "User")
    case "field.sftp.password": return i18nc("@label:textbox", "Password")
    case "field.sftp.password.clear": return i18nc("@option:check", "Remove the stored password")
    case "field.sftp.privateKey": return i18nc("@label:textbox", "Private key")
    case "field.sftp.privateKey.fromFile": return i18nc("@action:button", "From file…")
    case "field.sftp.privateKey.clear": return i18nc("@option:check", "Remove the stored key")
    case "field.sftp.passphrase": return i18nc("@label:textbox", "Passphrase of the key")
    case "field.sftp.passphrase.clear": return i18nc("@option:check", "Remove the stored passphrase")
    case "field.sftp.root": return i18nc("@label:textbox", "Folder on the server")
    case "field.sftp.hostKey": return i18nc("@label", "Host key")
    case "field.sftp.hostKey.clear": return i18nc("@action:button", "Forget the host key")
    }
    return t.text || ""
}

// detail translates a problem code: the detail of an error, or the reason of
// the check methods (bucket.checkName, bucket.checkLifecycleRule,
// bucket.checkPolicy, object.checkFolderName, job.validate, …), with the
// values its text shows (params of the error or check). "" for no code and
// for a code of a newer backend.
function detail(code, params) {
    const p = params || {}
    const range = p.min !== undefined && p.max !== undefined
    switch (code) {
    case "appLocked": return i18n("Octobucket is locked. Unlock it to continue.")
    case "unlockDenied": return i18n("You were not authenticated: the check was canceled or the password was wrong.")
    case "unlockInProgress": return i18n("The system is already asking for your password. Answer that dialog.")
    case "lockUnavailable": return p.reason ? lockReason(p.reason)
                                            : i18n("The system cannot ask for your password: no authentication dialog is running in this session.")
    case "lockAvailable": return i18n("The system can check your password: unlock Octobucket instead of turning the lock off.")
    case "lockNotEnabled": return i18n("The application lock is turned off.")
    case "lockIdleMinutes": return i18n("Enter from 1 to %1 minutes, or 0 to not lock when idle.", p.max)
    case "sseCBlocked": return i18n("The bucket refuses SSE-C: its encryption settings block customer-provided keys. Allow SSE-C in the default encryption settings of the bucket.")
    case "kindNotS3": return i18n("This connection is not to S3 storage.")
    case "featureUnsupported": return p.feature ? i18n("This connection does not support: %1.", featureName(p.feature))
                                                : i18n("This connection does not support this.")
    case "bucketNotFound": return i18n("The bucket does not exist.")
    case "bucketExists": return i18n("A bucket with this name already exists in this account. It was not created again; choose another name.")
    case "bucketLockUnconfirmed": return i18n("The provider answered that the bucket was created, but does not show Object Lock enabled on it: a bucket with this name may already have existed in this account. Do not rely on Object Lock for it; check its settings.")
    case "bucketNotEmpty": return i18n("The bucket was not deleted: it is not empty. Objects may have been written into it meanwhile, or the provider still lists objects it has just deleted.")
    case "bucketBusy": return i18n("The bucket was not deleted: the provider reports another operation on it in progress. Try again in a moment.")
    case "bucketGoneUnconfirmed": return i18n("The provider answered that the bucket does not exist, but did not confirm it: the bucket and its data may still be there. Refresh the bucket list in a few minutes and check before trying again.")
    case "writeUnconfirmed": return i18n("The storage accepted the write, but did not confirm that the object now there is the one written with your encryption key. The object may exist: check it before writing it again.")
    case "bucketEmptying": return p.since
        ? i18n("The provider has been emptying this bucket since %1 and would delete anything written into it, so nothing is written there. Stop the emptying first (Bucket Settings → Lifecycle).", Format.day(p.since))
        : i18n("The provider is emptying this bucket and would delete anything written into it, so nothing is written there. Stop the emptying first (Bucket Settings → Lifecycle).")
    case "bucketWritesActive": {
        const what = []
        if (p.uploads > 0)
            what.push(i18np("%1 upload", "%1 uploads", p.uploads))
        if (p.copies > 0)
            what.push(i18np("%1 copy", "%1 copies", p.copies))
        for (const name of (p.jobs || []))
            what.push(i18nc("%1 job name", "the job “%1”", name))
        return what.length > 0
            ? i18nc("%1 a list of what writes, e.g. 2 uploads, the job “nightly”",
                    "The emptying was not scheduled: this application is still writing into the bucket (%1), and the provider would delete it. Wait until that has finished, or cancel it, then try again.", what.join(", "))
            : i18n("The emptying was not scheduled: this application is still writing into the bucket, and the provider would delete it. Wait until that has finished, or cancel it, then try again.")
    }
    case "bucketEmptyingUnchecked": return p.reason
        ? i18n("Could not check whether the provider is emptying this bucket, so nothing was written: %1. Try again.", p.reason)
        : i18n("Could not check whether the provider is emptying this bucket, so nothing was written. Try again.")

    case "connectionNameRequired": return i18n("Enter a name.")
    case "warningUnacknowledged": return p.warning
        ? i18nc("%1 what the settings expose", "Not saved: confirm first that you want to save the connection like this. %1", connectionWarning(p.warning))
        : i18n("Not saved: confirm the warning first.")
    case "connectionSecretsLeft": return i18n("The connection was removed, but its credentials could not be deleted from the system keyring. Remove them there by hand if needed.")
    case "providerUnknown": return i18n("Choose a provider.")
    case "endpointRequired": return i18n("Enter the endpoint.")
    case "endpointNotHttp": return i18n("Enter an http:// or https:// URL.")
    case "endpointNotDerived": return i18n("No endpoint can be made from these values. Check them, or enter the endpoint by hand.")
    case "regionInvalid": return i18n("The region becomes part of the server address: use only lower-case letters, digits and hyphens, as in eu-central-1.")
    case "hostLabelInvalid": return i18n("This value becomes part of the server address: use only lower-case letters, digits and hyphens.")
    case "accountIdInvalid": return i18n("An account ID is 32 characters: digits 0–9 and letters a–f.")
    case "accessKeyIdRequired": return i18n("Enter the access key ID.")
    case "secretAccessKeyRequired": return i18n("Enter the secret access key.")
    case "fieldRequired": return i18n("Enter a value.")
    case "choiceUnknown": return i18n("Choose one of the offered values.")
    case "caCertInvalid": return i18n("The CA certificate is not a valid PEM certificate.")
    case "rootRequired": return i18n("Choose a folder.")
    case "rootNotAbsolute": return i18n("Enter an absolute path.")
    case "rootNotFound": return i18n("The folder does not exist.")
    case "rootNotDirectory": return i18n("This is not a folder.")
    case "rootParentFolder": return i18n("The folder of the connection must not contain \"..\".")
    case "folderLinked": return i18n("This folder or a folder in it may be a link to another folder: the server shows links as folders, so nothing was deleted or copied through it.")
    case "testKeyNotPem": return i18n("The key is not PEM text.")
    case "fileNotReadable": return p.path ? i18n("Cannot read the file %1.", p.path)
                                          : i18n("Cannot read the file.")
    case "fileTooLarge": return p.max !== undefined ? i18n("The file is larger than %1 KiB.", Math.floor(p.max / 1024))
                                                    : i18n("The file is too large.")
    case "fileEmpty": return i18n("The file is empty.")
    case "identityUnknown": return i18n("The server presented an identity this connection does not trust yet. Compare its fingerprint with the one the server's administrator gives you; to trust it, test the connection in its settings.")
    case "identityChanged": return p.pinned && p.presented
                                  ? i18n("The server presented another identity than the trusted one (trusted: %1, presented: %2). Someone may be intercepting the connection. If the server really changed, forget the trusted identity in the connection settings and test the connection again.", p.pinned, p.presented)
                                  : i18n("The server presented another identity than the trusted one. Someone may be intercepting the connection.")
    case "pinInvalid": return i18n("The trusted identity cannot be read. Forget it and test the connection again.")
    case "signInRequired": return i18n("Sign in to the service.")
    case "signInStale": return i18n("The sign-in is no longer valid (it expired, or the application was restarted). Sign in again.")
    case "signInDenied": return i18n("Access was refused on the page of the service.")
    case "signInTimedOut": return i18n("The sign-in was not finished in time. Sign in again.")
    case "signInFailed": return p.message ? i18n("The service refused the sign-in: %1", p.message)
                                          : i18n("The service refused the sign-in.")
    case "signInExpired": return i18n("The service no longer accepts the sign-in of this connection. Edit the connection and sign in again.")
    case "folderNameEmpty": return i18n("Enter a folder name.")
    case "folderNameSlash": return i18n("A folder name cannot contain \"/\". Create the folders one at a time.")
    case "folderNameUnsupported": return i18n("This storage cannot keep this name as it is: avoid \".\" and \"..\" as names, backslashes on servers with paths, and control characters.")
    case "keyListEmpty": return i18n("Enter at least one key.")
    case "keyListTooMany": return i18np("A list can hold at most %1 line.", "A list can hold at most %1 lines.", p.max)
    case "keyListBarePrefix": return i18n("A line of \"*\" alone would be the whole bucket: put the start of the keys before the star.")
    case "hostRequired": return i18n("Enter the server.")
    case "hostInvalid": return i18n("Enter a host name or IP address, without a scheme such as sftp:// and without a port or path.")
    case "portInvalid": return range ? i18n("Enter a port from %1 to %2.", p.min, p.max)
                                     : i18n("Enter a valid port number.")
    case "tlsModeUnknown": return i18n("Choose an encryption from the list.")
    case "userRequired": return i18n("Enter the user.")
    case "passwordOrKeyRequired": return i18n("Enter a password or a private key.")
    case "privateKeyInvalid": return i18n("This is not a private key in a format SSH reads (OpenSSH or PEM).")
    case "passphraseRequired": return i18n("The private key is encrypted: enter its passphrase.")
    case "passphraseWrong": return i18n("The passphrase does not decrypt the private key.")

    case "capExceeded": return i18n("The account has reached a daily cap of the storage provider (downloads or requests), so the request was refused. Raise the cap in the account settings of the provider (Caps & Alerts) or wait until it resets.")
    case "keyNotForS3": return i18n("The storage does not take this key ID for its S3 API. A master key does not work there: create an application key and enter its key ID and secret.")
    case "MissingNamespaceHeader": return i18n("Names ending in -<account ID>-<region>-an belong to the account's own namespace, and this one was not accepted as such. Check that the account ID and region in the name are those of this connection.")

    case "bucketNameLength": return range ? i18n("%1 to %2 characters.", p.min, p.max)
                                          : i18n("The name is too short or too long.")
    case "bucketNameChars": return i18n("Lowercase letters, digits, dots and hyphens; start and end with a letter or digit.")
    case "bucketNameAdjacent": return i18n("Dots and hyphens cannot be next to each other.")
    case "bucketNameIp": return i18n("Must not look like an IP address.")
    case "bucketNameReserved": return i18n("The provider reserves names that begin or end like this.")

    case "ruleIdRequired": return i18n("A rule needs an ID.")
    case "ruleIdTooLong": return p.max !== undefined ? i18n("The rule ID is longer than %1 characters.", p.max)
                                                     : i18n("The rule ID is too long.")
    case "ruleIdDuplicate": return i18n("Two rules have the same ID.")
    case "ruleNegativeDays": return i18n("Numbers of days and versions cannot be negative.")
    case "ruleTooManyDays": return i18n("More days than the provider allows.")
    case "ruleTooManyNewerVersions": return i18n("More versions to keep than the provider allows.")
    case "ruleExpirationWithMarkers": return i18n("Deleting objects and removing delete markers cannot be combined in one rule.")
    case "ruleNewerNeedsNoncurrent": return i18n("Keeping the newest old versions needs a number of days after which old versions are deleted.")
    case "ruleAbortWithTags": return i18n("Aborting unfinished uploads cannot be limited to tags.")
    case "ruleNoAction": return i18n("Choose at least one action.")
    case "ruleInvalidTags": return i18n("Enter one key=value per line, with a nonempty, unique key.")
    case "ruleTagsUnsupported": return i18n("This provider cannot limit lifecycle rules to tags.")
    case "ruleNoncurrentUnsupported": return i18n("This provider keeps no old versions or delete markers.")
    case "ruleAbortUnsupported": return i18n("This provider cannot abort unfinished uploads.")
    case "versioningCannotSuspend": return i18n("This provider cannot suspend versioning.")

    case "policyEmpty": return i18n("Enter a policy.")
    case "policyJsonSyntax": return p.line !== undefined ? i18n("The policy is not valid JSON: check line %1.", p.line)
                                                         : i18n("The policy is not valid JSON.")
    case "policyNotObject": return i18n("A policy is a JSON object: { … }.")
    case "policyTrailingData": return i18n("There is more text after the end of the policy.")
    case "policyNoStatement": return i18n("The policy needs a \"Statement\".")
    case "policyStatementEmpty": return i18n("The \"Statement\" list is empty: add at least one statement.")
    case "policyStatementType": return i18n("\"Statement\" must be an object or a list of objects.")
    case "policyRejected": return p.message ? i18n("The server rejected the policy: %1", p.message)
                                            : i18n("The server rejected the policy.")
    case "keyGrantFieldRequired": return i18n("Fill in this field.")
    case "keyGrantFieldFormat": return i18n("This is not a value of this field: check what you copied.")
    case "keyGrantLevelUnknown": return i18n("Choose an access level.")
    case "policyRisksUnconfirmed": return i18n("Not saved: what this policy does was not confirmed for this text. Check the warnings and save again.")
    case "policyLockout": return i18nc("%1 statement, %2 who, %3 actions",
        "Statement “%1” denies %2 changing or removing this policy (%3). If that includes you, you cannot undo it here: on AWS only the account's root user can then remove the policy.",
        p.statement, policyPrincipal(p.principal), (p.actions || []).join(", "))
    case "policyMayLockout": return i18nc("%1 statement, %2 who, %3 actions",
        "Statement “%1” may deny %2 changing or removing this policy (%3), depending on its condition. Where it applies to you, you cannot undo it here: on AWS only the account's root user can then remove the policy.",
        p.statement, policyPrincipal(p.principal), (p.actions || []).join(", "))
    case "policyDeniesEveryone": return i18nc("%1 statement, %2 who, %3 actions",
        "Statement “%1” denies %2 these actions on this bucket: %3.",
        p.statement, policyPrincipal(p.principal), (p.actions || []).join(", "))
    case "policyMayDenyEveryone": return i18nc("%1 statement, %2 who, %3 actions",
        "Statement “%1” may deny %2 these actions on this bucket, depending on its condition: %3.",
        p.statement, policyPrincipal(p.principal), (p.actions || []).join(", "))
    case "policyPublic": return i18nc("%1 statement, %2 who, %3 actions, %4 resources",
        "Statement “%1” lets %2 do this without signing in: %3 on %4.",
        p.statement, policyPrincipal(p.principal), (p.actions || []).join(", "), policyResources(p.resources))
    case "policyMayBePublic": return i18nc("%1 statement, %2 who, %3 actions, %4 resources",
        "Statement “%1” may let %2 do this without signing in, depending on its condition: %3 on %4.",
        p.statement, policyPrincipal(p.principal), (p.actions || []).join(", "), policyResources(p.resources))

    case "lifecycleChanged": return i18n("Not saved: the lifecycle rules were not loaded, or they changed on the server since. Reload them and make your changes again.")
    case "policyChanged": return i18n("Not saved: the bucket policy was not loaded, or it changed on the server since. Reload it and make your changes again.")
    case "abortPlanChanged": return p.count !== undefined
        ? i18np("Nothing was aborted: the unfinished uploads changed since the confirmation, and %1 would be aborted now. Check and confirm again.",
                "Nothing was aborted: the unfinished uploads changed since the confirmation, and %1 would be aborted now. Check and confirm again.", p.count)
        : i18n("Nothing was aborted: the unfinished uploads changed since the confirmation. Check and confirm again.")

    case "notDeleted": return i18n("The object is not deleted any more: there is nothing to restore.")
    case "noVersions": return i18n("No version of the object is left, only delete markers: it cannot be restored.")

    case "governanceRetention": return i18n("This version is protected by GOVERNANCE retention.")
    case "complianceRetention": return i18n("This version is protected by COMPLIANCE retention: nobody can delete it before the retention date.")
    case "legalHold": return i18n("This version is under legal hold.")
    case "lockStateUnknown": return p.message !== undefined
        ? i18n("The storage refused: %1. Whether Object Lock protects this version could not be read: %2.", p.message, p.reason)
        : i18n("The storage refused, and whether Object Lock protects this version could not be read.")
    case "retentionModeUnknown": return i18n("Choose one of the offered retention modes.")
    case "retentionPeriodRequired": return i18n("Enter how long to retain: a number of days or years greater than zero.")
    case "retentionNotFuture": return i18n("The retention date must be in the future.")
    case "retentionTooLong": return p.maxYears !== undefined ? i18np("Retention cannot exceed %1 year.", "Retention cannot exceed %1 years.", p.maxYears)
                                                             : i18n("The retention is longer than the provider allows.")
    case "retentionTooManyDays": return p.max !== undefined ? i18np("The default retention cannot exceed %1 day.", "The default retention cannot exceed %1 days.", p.max)
                                                            : i18n("The default retention is longer than the provider allows.")
    case "retentionTooManyYears": return p.max !== undefined ? i18np("The default retention cannot exceed %1 year.", "The default retention cannot exceed %1 years.", p.max)
                                                             : i18n("The default retention is longer than the provider allows.")
    case "retentionCannotShorten": return i18n("This retention cannot be shortened by anyone. It can only be extended.")
    case "retentionCannotChangeMode": return i18n("This retention cannot be changed to another mode or removed by anyone.")
    case "retentionNeedsBypass": return i18n("Shortening or removing this retention needs the bypass of governance retention.")
    case "retentionNeedsConfirmation": return i18n("Nobody can undo this retention: confirm it first.")
    case "retentionConfirmationMismatch": return i18n("Not saved: the retention is not the one you confirmed (it was changed, or confirmed too long ago). Check the date and confirm again.")

    case "jobNameRequired": return i18n("Enter a name.")
    case "jobMode": return i18n("Choose to synchronize, copy or move.")
    case "jobEndpointType": return i18n("Choose a folder or a bucket.")
    case "jobPathNotAbsolute": return i18n("Choose a folder.")
    case "jobPathNotDirectory": return i18n("This is a file, or a file stands where the folder would be. Choose a folder.")
    case "jobConnectionNotFound": return i18n("The connection no longer exists.")
    case "jobBucketRequired": return i18n("Choose a bucket.")
    case "jobPathOutside": return i18n("The path leaves the connection's folder (it contains \"..\").")
    case "jobPrefixUnsupported": return i18n("This path cannot be used as it is: remove the leading slash, empty parts (//), \".\" or \"..\" parts and control characters.")
    case "jobSyncUnsupported": return i18n("This provider cannot be synchronized.")
    case "jobBothLocal": return i18n("One side must be a bucket.")
    case "jobSame": return i18n("Source and destination are the same.")
    case "jobOverlap": return i18n("Source and destination overlap. Choose another bucket or folders that are not inside each other.")
    case "jobTransfers": return range ? i18n("From %1 to %2 parallel transfers.", p.min, p.max)
                                      : i18n("The number of parallel transfers is out of range.")
    case "jobRetries": return range ? i18n("From %1 to %2 retries.", p.min, p.max)
                                    : i18n("The number of retries is out of range.")
    case "jobBandwidth": return range ? i18n("The bandwidth limit must be from %1 to %2 MB/s.", p.min, p.max)
                                      : i18n("The bandwidth limit is out of range.")
    case "jobSourceNotFound": return i18n("The source folder does not exist.")
    case "jobMaxDelete": return range ? i18n("The delete threshold must be from %1 to %2.", p.min, p.max)
                                      : i18n("The delete threshold is out of range.")
    case "jobActive": return i18n("The job is already running.")
    case "jobNoDryRun": return i18n("Run a dry run first: a sync can delete files.")
    case "jobDryRunStale": return i18n("The dry run is outdated. Run it again: a sync can delete files.")
    case "jobTooManyDeletes": return i18n("The sync would delete more files than its threshold allows. Confirm the number of deletions to start it.")
    case "jobSourceEmpty": return i18n("The source has no files, so the sync would delete every file it covers in the destination. An unmounted disk or network share looks exactly like an empty folder. Check the source, then confirm the number of deletions to start it.")
    case "jobMostDeleted": return i18n("The sync would delete more than half of the files it covers in the destination. Confirm the number of deletions to start it.")
    case "jobMaxDeleteReached": return i18n("Stopped: more files would have been deleted than the dry run showed. Run the dry run again.")
    case "jobKeyNotFound": return i18n("The chosen encryption key no longer exists. Choose another one.")
    case "jobSseCUnsafeRedirect": return i18n("The job runner can forward customer keys on a redirect. Use the file browser to copy, upload or download encrypted objects.")
    case "jobKeyUnsupported": return i18n("This side cannot use an encryption key: the provider has no customer keys (SSE-C), or it is a local folder.")
    case "jobDestKeyRequired": return i18n("The destination bucket encrypts new files with a key by default. Choose the key to write with.")
    case "jobChecksumWithKey": return i18n("Checksums cannot be compared for files encrypted with a key. Turn off the checksum comparison.")
    case "jobFilterPattern": return p.maxStars !== undefined
        ? i18np("A filter pattern is invalid: check the brackets [ ] and braces { }, and use at most %1 star in a row.",
                "A filter pattern is invalid: check the brackets [ ] and braces { }, and use at most %1 stars in a row.", p.maxStars)
        : i18n("A filter pattern is invalid: check the brackets [ ] and braces { }.")
    case "jobFilterDirPattern": return i18n("A pattern cannot end with \"/\". To match everything in a folder, write \"folder/**\".")
    case "jobFilterTooMany": return p.max !== undefined ? i18n("At most %1 patterns per list.", p.max)
                                                        : i18n("Too many patterns in a list.")
    case "jobFilterSize": return i18n("File sizes cannot be negative, and the minimum size cannot exceed the maximum.")
    case "jobFilterAge": return i18n("File ages cannot be negative, and the minimum age cannot exceed the maximum.")
    case "jobDeleteExcludedMode": return i18n("Only a sync can delete excluded files from the destination.")
    case "jobSourceKeys": return i18n("Some source files cannot be read with the chosen source key: they are encrypted with another key, with none, or need a key. Choose the right key, or limit the job to a folder whose files share one key.")
    case "jobDestEncrypted": return i18n("Files in the destination are encrypted with a key, and the job would write without one. Choose the destination key.")
    case "jobDestKeys": return i18n("Files in the destination are encrypted with another key: the job would leave the bucket with mixed keys. Copy into an empty bucket, or into one under the same key.")
    case "jobCustomerKeyObjects": return p.count !== undefined && p.example !== undefined
        ? i18np("%1 file in this folder is known to be encrypted with a customer key (SSE-C), for example “%2”. Jobs cannot read or write such files on this storage. If they were deleted or rewritten without a key, open the folder in the browser and run Check Whole Folder… → Check every object to update what the app knows. Otherwise choose another folder, or copy the files with the file browser.",
                "%1 files in this folder are known to be encrypted with a customer key (SSE-C), for example “%2”. Jobs cannot read or write such files on this storage. If they were deleted or rewritten without a key, open the folder in the browser and run Check Whole Folder… → Check every object to update what the app knows. Otherwise choose another folder, or copy the files with the file browser.",
                p.count, p.example)
        : i18n("Files in this folder are known to be encrypted with a customer key (SSE-C), and jobs cannot read or write such files on this storage. If they were deleted or rewritten without a key, open the folder in the browser and run Check Whole Folder… → Check every object to update what the app knows. Otherwise choose another folder, or copy the files with the file browser.")
    case "jobVerifyFailed":return i18n("Some written files cannot be read with the destination key.")
    case "jobKeyInUse": return i18n("A sync job reads or writes with this key. Change the job first.")
    case "keyInUse": return i18n("The key was not deleted: a running or queued transfer, copy or other operation uses it, and what it writes would become unreadable. Wait until it ends or stop it, then delete the key.")

    case "keyNameRequired": return i18n("Enter a name.")
    case "keyNameTaken": return i18n("A key with this name already exists.")
    case "keyMaterialRequired": return i18n("Enter the key or choose a key file.")
    case "keyMaterialEncoding": return i18n("This is neither base64 nor hex.")
    case "keyMaterialLength": return p.bits !== undefined && p.wantBits !== undefined
        ? i18nc("%1 bits needed, %2 bits recognized, %3 encoding",
                "Exactly %1 bits are needed, but %2 were recognized (%3). The key was probably not copied whole.",
                p.wantBits, p.bits, p.format)
        : i18n("The key has the wrong length. It was probably not copied whole.")
    case "keyDuplicate": return p.name !== undefined
        ? i18n("This key is already in the vault as “%1” (fingerprint %2). There is no need to import it again.",
               p.name, Format.fingerprint(p.fingerprint))
        : i18n("This key is already in the vault. There is no need to import it again.")
    case "keyKnownObjects": return p.objects === 0 && p.places > 0
        ? i18np("The key was not deleted: objects in %1 bucket were encrypted with it, and older versions of them may still need it. Check and confirm again.",
                "The key was not deleted: objects in %1 buckets were encrypted with it, and older versions of them may still need it. Check and confirm again.",
                p.places)
        : p.objects !== undefined
        ? i18np("The key was not deleted: %1 known object is encrypted with it and would become unreadable. Check the number and confirm again.",
                "The key was not deleted: %1 known objects are encrypted with it and would become unreadable. Check the number and confirm again.",
                p.objects)
        : i18n("The key was not deleted: known objects are encrypted with it and would become unreadable.")

    case "folderNotEmpty": return i18n("This storage deletes only empty folders, and a selected folder is not empty. Delete what is in it first.")

    case "copyNothing": return i18n("Nothing is selected.")
    case "copySameFolder": return i18n("The objects are already in this folder.")
    case "copyIntoItself": return i18n("A folder cannot be copied into itself.")
    case "copyUnsupported": return i18n("This connection cannot copy objects.")
    case "copyOverlap": return i18n("Some objects would be copied onto other selected objects. Copy them in separate steps.")
    case "copyDestLeadingSlash": return i18n("Type the folder without the leading “/”: it is counted from the root already. A folder whose name really begins with “/” can be chosen in the list instead.")
    case "copyDestEmptyElement": return i18n("The folder has an empty name between two slashes (“//”). Type each folder name once, separated by a single “/”.")
    case "copyDestDotElement": return i18n("The folder cannot contain “.” or “..” as a name. Type the path from the root without them.")
    case "copyMoveUnsupported": return i18n("This provider cannot move objects safely: it cannot delete an original only if it is still the object copied. Copy the objects instead and delete the originals yourself.")
    case "copyMoveVersioned": return i18n("Objects cannot be moved out of a bucket that has or had versioning: deleting an original would leave its history behind. Copy the objects instead.")
    case "copyKeyNotPath": return i18n("Not copied: the name of this object is not a valid file path (it has an empty, “.” or “..” part), so the file would get another name. Rename the object first.")
    case "copySourceChanged": return i18n("Not copied: the original changed while it was being copied. Nothing was written; copy it again.")
    case "copyTempNoSpace": return i18n("Not copied: there is no room for the object in the temporary folder of this computer. Free some disk space and copy it again.")

    case "nothingToUpload": return i18n("Nothing was uploaded: there is no file to upload in it.")
    case "uploadBatchCollision": return i18nc("%1 a key, %2 a list of local paths",
                                              "Not uploaded: these files and folders would all be stored as “%1”, one over the other: %2. Upload them one at a time, or rename them first.",
                                              p.key || "", (p.paths || []).join(", "))
    case "localFileChanged": return i18n("Not uploaded: the file changed after the upload was planned (it was replaced or now leads elsewhere). Check it and upload it again.")
    case "nothingToDownload": return i18n("Nothing was downloaded: no object in the folder can be stored under its name here.")
    }
    return ""
}

// policyPrincipal names who a statement of a policy risk applies to.
function policyPrincipal(code) {
    switch (code) {
    case "everyone": return i18nc("who a policy statement applies to", "everyone, including anonymous users")
    case "everyoneExcept": return i18nc("who a policy statement applies to", "everyone except the principals it names")
    }
    return i18nc("who a policy statement applies to", "the principals it names (possibly the keys of this connection)")
}

function policyResources(list) {
    return list && list.length > 0 ? list.join(", ") : i18nc("policy resources", "everything")
}

// connectionWarning explains a warning code of the settings of a connection
// (provider.resolve warnings, connection.test warnings, connection.profile);
// "" for a code of a newer backend.
function connectionWarning(code) {
    switch (code) {
    case "plainHttp": return i18n("This endpoint uses plain HTTP: the access key ID, a session token, the signed requests (which can be replayed) and all your data travel unencrypted, readable and changeable by anyone on the way. Use https:// unless the server is on a network you trust.")
    case "insecureTls": return i18n("The server's certificate is not verified: anyone between you and the server could read or change your data.")
    case "insecureTlsCustomerKeys": return i18n("Your own encryption keys (SSE-C) travel with the requests to this server, whose identity is not verified: whoever intercepts the connection gets the keys.")
    }
    return ""
}

// uploadSkipped counts the entries of an upload skipped for the reason code
// (skippedCounts of transfer.upload); "" for a code of a newer backend.
function uploadSkipped(code, n) {
    switch (code) {
    case "symlink": return i18np("%1 symbolic link (links inside a folder are not followed)", "%1 symbolic links (links inside a folder are not followed)", n)
    case "special": return i18np("%1 special file (socket, pipe or device)", "%1 special files (sockets, pipes or devices)", n)
    case "emptyFolder": return i18np("%1 empty folder (no object is made for it)", "%1 empty folders (no object is made for them)", n)
    }
    return ""
}

// uploadSkipReason names the reason code of one skipped entry.
function uploadSkipReason(code) {
    switch (code) {
    case "symlink": return i18nc("@item why not uploaded", "symbolic link")
    case "special": return i18nc("@item why not uploaded", "special file")
    case "emptyFolder": return i18nc("@item why not uploaded", "empty folder")
    }
    return code
}

// downloadSkipped counts the objects of a folder download skipped for the
// reason code (skippedCounts of transfer.downloadFolder); "" for a code of a
// newer backend.
function downloadSkipped(code, n) {
    switch (code) {
    case "badKey": return i18np("%1 object whose key has an empty, “.” or “..” part", "%1 objects whose keys have an empty, “.” or “..” part", n)
    case "badName": return i18np("%1 object with a name this system cannot store", "%1 objects with names this system cannot store", n)
    case "fileFolderClash": return i18np("%1 object with the name of a folder next to it", "%1 objects with the names of folders next to them", n)
    case "caseClash": return i18np("%1 object whose name differs from another only in case", "%1 objects whose names differ from others only in case", n)
    }
    return ""
}

// downloadSkipReason names the reason code of one skipped object.
function downloadSkipReason(code) {
    switch (code) {
    case "badKey": return i18nc("@item why not downloaded", "the key names no file")
    case "badName": return i18nc("@item why not downloaded", "name not allowed here")
    case "fileFolderClash": return i18nc("@item why not downloaded", "a folder has the same name")
    case "caseClash": return i18nc("@item why not downloaded", "differs from another name only in case")
    }
    return code
}

// jobSkipped counts the entries of the source a job leaves out for the
// reason code (skipped.counts of a run or a dry run); "" for a code of a
// newer backend.
function jobSkipped(code, n) {
    switch (code) {
    case "symlink": return i18np("%1 symbolic link (links are not followed)", "%1 symbolic links (links are not followed)", n)
    case "special": return i18np("%1 special file (socket, pipe or device)", "%1 special files (sockets, pipes or devices)", n)
    }
    return ""
}

// jobSkipReason names the reason code of one entry a job leaves out.
function jobSkipReason(code) {
    switch (code) {
    case "symlink": return i18nc("@item why not copied", "symbolic link")
    case "special": return i18nc("@item why not copied", "special file")
    }
    return code
}

// versionLock says what keeps a version from being deleted: the
// deleteBlocked code of object.getRetention, with the formatted retain-until
// date (until, "" when the version has no retention).
function versionLock(code, until) {
    switch (code) {
    case "governanceRetention": return i18n("GOVERNANCE until %1: deleting it earlier needs the bypass permission.", until)
    case "complianceRetention": return i18n("COMPLIANCE until %1: nobody can delete it before then.", until)
    case "legalHold": return i18n("Legal hold: it cannot be deleted until the hold is removed.")
    case "": return until !== ""
        ? i18n("Not protected: the retention ended on %1. It can be deleted.", until)
        : i18n("Not protected: it can be deleted.")
    }
    return code
}

// restoreSkipped counts the keys object.restore skipped for one reason code.
function restoreSkipped(code, n) {
    switch (code) {
    case "notDeleted": return i18np("%1 was no longer deleted.", "%1 were no longer deleted.", n)
    case "noVersions": return i18np("%1 cannot be restored: no version of it is left.", "%1 cannot be restored: no version of them is left.", n)
    }
    return ""
}

// emptyWarning explains a warning of bucket.scheduleEmpty: a part of the
// emptying the provider did not take over, or that what it stored is unknown.
function emptyWarning(code) {
    switch (code) {
    case "current": return i18n("The provider did not accept deleting current objects, so nothing is deleted automatically. Use “Delete everything now” instead.")
    case "versions": return i18n("The provider does not delete old versions by rule, so the bucket will not become empty on its own.")
    case "markers": return i18n("Leftover delete markers are not removed by rule; “Delete everything now” clears them quickly at the end.")
    case "uploads": return i18n("This provider does not abort unfinished uploads by rule; if any are left, “Delete everything now” removes them quickly at the end.")
    case "unconfirmed": return i18n("The provider accepted the emptying rules but did not show them when they were read back, so it is not confirmed what it stored. Some providers apply lifecycle rules with a delay: check Bucket Settings → Lifecycle in a few minutes before relying on it.")
    }
    return code
}

// policyTemplateName names a template of bucket.policyTemplates; "" for an id
// of a newer backend.
function policyTemplateName(id) {
    switch (id) {
    case "publicRead": return i18nc("@action:inmenu", "Public read for “public/”")
    case "denyHttp": return i18nc("@action:inmenu", "Deny unencrypted (HTTP) access")
    case "requireSseC": return i18nc("@action:inmenu", "Refuse uploads without an SSE-C key")
    }
    return ""
}

// keyGrantLevelName names an access level of a key grant (keyGrants params
// levels); "" for a level of a newer backend.
function keyGrantLevelName(level) {
    switch (level) {
    case "read": return i18nc("@item access level", "Read only")
    case "readWrite": return i18nc("@item access level", "Read and write")
    }
    return ""
}

// lockReason explains why the application lock or one of its triggers
// cannot be used here (reason of lock.profile); "" for a code of a newer
// backend.
function lockReason(code) {
    switch (code) {
    case "lockServiceUnavailable": return i18n("The system service that checks your password (polkit) cannot be reached. In a Flatpak the lock is not available.")
    case "lockNotInstalled": return i18n("The system does not know how to unlock Octobucket: its polkit policy is not installed. Install Octobucket from a package, or ask your administrator.")
    case "lockScreenWatchUnavailable": return i18n("The screen lock of the desktop cannot be watched here.")
    }
    return ""
}

// startupFailure explains the code of the startupFailed notification
// (Backend.startupFailure); "" for a code of a newer backend.
function startupFailure(code) {
    switch (code) {
    case "alreadyRunning": return i18n("Octobucket is already running. Switch to its window: two copies working with the same settings would overwrite each other's connections, keys and jobs.")
    case "agentBusy": return i18n("An agent (octod mcp) is working with your storages right now, without this window. Open Octobucket again when it has finished, or end the agent's session.")
    }
    return ""
}

// errorText returns what to show for an error {kind, message, detail}.
function errorText(err) {
    if (!err)
        return ""
    const known = detail(err.detail, err.params)
    if (known)
        return known
    if (err.kind === "accessDenied")
        return i18nc("%1 the storage's answer", "The storage refused access (%1). What this key may do here is set by the bucket policy and the key's own permissions.", err.message)
    return err.message
}
