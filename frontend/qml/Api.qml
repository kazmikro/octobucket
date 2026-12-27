// SPDX-License-Identifier: Apache-2.0
// The backend methods the QML calls: every call goes through a function here
// (done(result, error); the return value is the call id for Backend.cancel).
// Go test app/methods_test.go checks that each method is registered in the
// backend; docs/rpc.md describes the params and results.
pragma Singleton
import QtQuick
import org.octobucket.app

QtObject {
    function appActivity(params, done) { return Backend.call("app.activity", params, done) }
    function bucketAbortUploads(params, done) { return Backend.call("bucket.abortUploads", params, done) }
    function bucketAddKeyGrant(params, done) { return Backend.call("bucket.addKeyGrant", params, done) }
    function bucketCancelEmpty(params, done) { return Backend.call("bucket.cancelEmpty", params, done) }
    function bucketCheckKeyGrant(params, done) { return Backend.call("bucket.checkKeyGrant", params, done) }
    function bucketCheckLifecycleRule(params, done) { return Backend.call("bucket.checkLifecycleRule", params, done) }
    function bucketCheckName(params, done) { return Backend.call("bucket.checkName", params, done) }
    function bucketCheckObjectLockDefault(params, done) { return Backend.call("bucket.checkObjectLockDefault", params, done) }
    function bucketCheckPolicy(params, done) { return Backend.call("bucket.checkPolicy", params, done) }
    function bucketCreate(params, done) { return Backend.call("bucket.create", params, done) }
    function bucketDelete(params, done) { return Backend.call("bucket.delete", params, done) }
    function bucketDeletePolicy(params, done) { return Backend.call("bucket.deletePolicy", params, done) }
    function bucketEmptyState(params, done) { return Backend.call("bucket.emptyState", params, done) }
    function bucketGetLifecycle(params, done) { return Backend.call("bucket.getLifecycle", params, done) }
    function bucketGetObjectLock(params, done) { return Backend.call("bucket.getObjectLock", params, done) }
    function bucketGetPolicy(params, done) { return Backend.call("bucket.getPolicy", params, done) }
    function bucketInfo(params, done) { return Backend.call("bucket.info", params, done) }
    function bucketKeyGrants(params, done) { return Backend.call("bucket.keyGrants", params, done) }
    function bucketList(params, done) { return Backend.call("bucket.list", params, done) }
    function bucketListUploads(params, done) { return Backend.call("bucket.listUploads", params, done) }
    function bucketPlanAbortUploads(params, done) { return Backend.call("bucket.planAbortUploads", params, done) }
    function bucketPolicyTemplates(params, done) { return Backend.call("bucket.policyTemplates", params, done) }
    function bucketPutLifecycle(params, done) { return Backend.call("bucket.putLifecycle", params, done) }
    function bucketPutPolicy(params, done) { return Backend.call("bucket.putPolicy", params, done) }
    function bucketRemoveKeyGrant(params, done) { return Backend.call("bucket.removeKeyGrant", params, done) }
    function bucketScheduleEmpty(params, done) { return Backend.call("bucket.scheduleEmpty", params, done) }
    function bucketSetObjectLockDefault(params, done) { return Backend.call("bucket.setObjectLockDefault", params, done) }
    function bucketSetVersioning(params, done) { return Backend.call("bucket.setVersioning", params, done) }

    function connectionCreate(params, done) { return Backend.call("connection.create", params, done) }
    function connectionDelete(params, done) { return Backend.call("connection.delete", params, done) }
    function connectionGet(params, done) { return Backend.call("connection.get", params, done) }
    function connectionKeyedObjects(params, done) { return Backend.call("connection.keyedObjects", params, done) }
    function connectionList(params, done) { return Backend.call("connection.list", params, done) }
    function connectionProfile(params, done) { return Backend.call("connection.profile", params, done) }
    function connectionTest(params, done) { return Backend.call("connection.test", params, done) }
    function connectionUpdate(params, done) { return Backend.call("connection.update", params, done) }

    function copyCancel(params, done) { return Backend.call("copy.cancel", params, done) }
    function copyCheck(params, done) { return Backend.call("copy.check", params, done) }
    function copyList(params, done) { return Backend.call("copy.list", params, done) }
    function copyStart(params, done) { return Backend.call("copy.start", params, done) }

    function encryptionCheck(params, done) { return Backend.call("encryption.check", params, done) }
    function encryptionFind(params, done) { return Backend.call("encryption.find", params, done) }
    function encryptionScanCancel(params, done) { return Backend.call("encryption.scan.cancel", params, done) }
    function encryptionScanStart(params, done) { return Backend.call("encryption.scan.start", params, done) }
    function encryptionSummary(params, done) { return Backend.call("encryption.summary", params, done) }
    function encryptionVerify(params, done) { return Backend.call("encryption.verify", params, done) }

    function jobCancel(params, done) { return Backend.call("job.cancel", params, done) }
    function jobCreate(params, done) { return Backend.call("job.create", params, done) }
    function jobDefaults(params, done) { return Backend.call("job.defaults", params, done) }
    function jobDelete(params, done) { return Backend.call("job.delete", params, done) }
    function jobDryRun(params, done) { return Backend.call("job.dryRun", params, done) }
    function jobRun(params, done) { return Backend.call("job.run", params, done) }
    function jobUpdate(params, done) { return Backend.call("job.update", params, done) }
    function jobValidate(params, done) { return Backend.call("job.validate", params, done) }

    function keyCheck(params, done) { return Backend.call("key.check", params, done) }
    function keyClearDefault(params, done) { return Backend.call("key.clearDefault", params, done) }
    function keyDefaults(params, done) { return Backend.call("key.defaults", params, done) }
    function keyDelete(params, done) { return Backend.call("key.delete", params, done) }
    function keyImport(params, done) { return Backend.call("key.import", params, done) }
    function keyList(params, done) { return Backend.call("key.list", params, done) }
    function keyRename(params, done) { return Backend.call("key.rename", params, done) }
    function keySetDefault(params, done) { return Backend.call("key.setDefault", params, done) }

    function localStat(params, done) { return Backend.call("local.stat", params, done) }

    function lockDisable(params, done) { return Backend.call("lock.disable", params, done) }
    function lockLock(params, done) { return Backend.call("lock.lock", params, done) }
    function lockProfile(params, done) { return Backend.call("lock.profile", params, done) }
    function lockSetSettings(params, done) { return Backend.call("lock.setSettings", params, done) }
    function lockState(params, done) { return Backend.call("lock.state", params, done) }
    function lockTrigger(params, done) { return Backend.call("lock.trigger", params, done) }
    function lockUnlock(params, done) { return Backend.call("lock.unlock", params, done) }

    function signinCancel(params, done) { return Backend.call("signin.cancel", params, done) }
    function signinComplete(params, done) { return Backend.call("signin.complete", params, done) }
    function signinStart(params, done) { return Backend.call("signin.start", params, done) }
    function signinWait(params, done) { return Backend.call("signin.wait", params, done) }

    function objectCheckFolderName(params, done) { return Backend.call("object.checkFolderName", params, done) }
    function objectCheckList(params, done) { return Backend.call("object.checkList", params, done) }
    function objectCheckRetention(params, done) { return Backend.call("object.checkRetention", params, done) }
    function objectCount(params, done) { return Backend.call("object.count", params, done) }
    function objectCreateFolder(params, done) { return Backend.call("object.createFolder", params, done) }
    function objectDelete(params, done) { return Backend.call("object.delete", params, done) }
    function objectDeleteVersion(params, done) { return Backend.call("object.deleteVersion", params, done) }
    function objectDeleteVersionBypass(params, done) { return Backend.call("object.deleteVersionBypass", params, done) }
    function objectExportList(params, done) { return Backend.call("object.exportList", params, done) }
    function objectGetRetention(params, done) { return Backend.call("object.getRetention", params, done) }
    function objectHead(params, done) { return Backend.call("object.head", params, done) }
    function objectList(params, done) { return Backend.call("object.list", params, done) }
    function objectPromoteVersion(params, done) { return Backend.call("object.promoteVersion", params, done) }
    function objectPutRetention(params, done) { return Backend.call("object.putRetention", params, done) }
    function objectRestore(params, done) { return Backend.call("object.restore", params, done) }
    function objectSetLegalHold(params, done) { return Backend.call("object.setLegalHold", params, done) }

    function providerList(params, done) { return Backend.call("provider.list", params, done) }
    function providerProfile(params, done) { return Backend.call("provider.profile", params, done) }
    function providerResolve(params, done) { return Backend.call("provider.resolve", params, done) }
}
