import pkg from '../package.json'

/**
 * The SDK's version: package.json's, read here and nowhere else, so the number a
 * manifest is checked against is the number the package is published as.
 *
 * Semantic: a removed or changed export is a major, an added one a minor. A
 * module declares the range it supports (`Manifest.sdk`) and the shell refuses
 * one whose range excludes this.
 */
export const SDK_VERSION: string = pkg.version
