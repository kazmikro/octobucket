// SPDX-License-Identifier: Apache-2.0
// Profiles of connections and buckets (connection.profile): what the UI may
// offer. The backend decides; the UI hides a feature only when it is
// "unsupported" and treats "unknown" (and a profile still loading) as
// available.
pragma Singleton
import QtQuick
import org.octobucket.app

QtObject {
    id: profiles

    // Bumped whenever an entry arrives or goes; get() reads it, so bindings
    // that call get() are evaluated again.
    property int revision: 0
    // "connectionId/bucket" → profile, or {error} when it could not be loaded.
    // Mutated in place: only revision notifies.
    property var entries: ({})
    property var callbacks: ({})

    function key(connectionId, bucket) {
        return connectionId + "/" + (bucket || "")
    }

    // load calls back with (profile, error) once known; without bucket the
    // provider's matrix (no request to the server), with one the probed
    // profile of the bucket.
    function load(connectionId, bucket, callback) {
        const k = key(connectionId, bucket)
        const e = entries[k]
        if (e) {
            if (callback)
                callback(e.error ? null : e, e.error || null)
            return
        }
        if (callbacks[k]) {
            if (callback)
                callbacks[k].push(callback)
            return
        }
        callbacks[k] = callback ? [callback] : []
        const params = { connectionId: connectionId }
        if (bucket)
            params.bucket = bucket
        const waiting = callbacks[k]
        Api.connectionProfile(params, (r, err) => {
            // Invalidated or primed meanwhile: this answer is stale.
            const current = callbacks[k] === waiting
            if (current) {
                delete callbacks[k]
                entries[k] = err ? { error: err } : r
                revision++
            }
            for (const cb of waiting)
                cb(err ? null : r, err || null)
        })
    }

    // get returns the cached profile, or null while it loads or when it
    // could not be loaded; it starts the load.
    function get(connectionId, bucket) {
        void revision
        if (!connectionId)
            return null
        const e = entries[key(connectionId, bucket)]
        if (!e) {
            Qt.callLater(() => load(connectionId, bucket || "", null))
            return null
        }
        return e.error ? null : e
    }

    // error is the error of a failed load ("" if none).
    function error(connectionId, bucket) {
        void revision
        const e = entries[key(connectionId, bucket)]
        return e && e.error ? e.error.message : ""
    }

    // loaded: get() has an answer, or the load failed.
    function loaded(connectionId, bucket) {
        void revision
        return !!entries[key(connectionId, bucket)]
    }

    // invalidate forgets the profiles of a connection (after it was edited
    // or removed).
    function invalidate(connectionId) {
        const prefix = connectionId + "/"
        for (const k of Object.keys(entries))
            if (k.startsWith(prefix))
                delete entries[k]
        for (const k of Object.keys(callbacks))
            if (k.startsWith(prefix))
                delete callbacks[k]
        revision++
    }

    // prime stores a profile as if it had been loaded (tests).
    function prime(connectionId, bucket, profile) {
        const k = key(connectionId, bucket)
        delete callbacks[k]
        entries[k] = profile
        revision++
    }

    function feature(profile, id) {
        if (!profile || !profile.features)
            return null
        return profile.features.find(f => f.id === id) || null
    }

    function status(profile, id) {
        const f = feature(profile, id)
        return f ? f.status : "unknown"
    }

    function params(profile, id) {
        const f = feature(profile, id)
        return f && f.params ? f.params : ({})
    }

    function available(profile, id) {
        return status(profile, id) !== "unsupported"
    }

    // addressing is how the profile's connection names places: "buckets",
    // "paths" (folders from its root, no buckets) or "none"; "" while the
    // profile loads.
    function addressing(profile) {
        return profile && profile.addressing ? profile.addressing : ""
    }
}
