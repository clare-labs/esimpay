// typescript-eslint needs the JS compiler API, which TypeScript 7 no longer ships.
// Give the lint packages their own TypeScript 6; `tsc` stays on 7.
// Remove this hook once typescript-eslint supports TypeScript 7.
function readPackage(pkg) {
  const isLintPackage = /^(@typescript-eslint\/|typescript-eslint$|ts-api-utils$)/.test(pkg.name)
  if (isLintPackage && pkg.peerDependencies?.typescript) {
    const { typescript: _unused, ...peers } = pkg.peerDependencies
    pkg.peerDependencies = peers
    pkg.dependencies = { ...pkg.dependencies, typescript: 'npm:@typescript/typescript6@6.0.2' }
  }
  return pkg
}

module.exports = { hooks: { readPackage } }
