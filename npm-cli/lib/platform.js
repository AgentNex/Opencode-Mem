// Platform and release naming for the Opencode-Mem CLI wrapper.
// Pure functions so they can be tested without touching the network.

export function detectOS(env = process.env, platform = process.platform) {
  // Node on Termux reports platform "android"; Termux is also seen as "linux"
  // on some setups, so the environment check covers both.
  if (platform === 'android') return 'android';
  if (platform === 'linux') {
    const prefix = env.PREFIX ?? ''
    if (prefix.includes('com.termux') || env.ANDROID_ROOT) return 'android';
    return 'linux';
  }
  if (platform === 'darwin') return 'darwin';
  return null;
}

export function detectArch(arch = process.arch) {
  if (arch === 'arm64') return 'arm64';
  if (arch === 'x64') return 'amd64';
  return null;
}

export function assetName(os, arch) {
  return `opencode-mem_${os}_${arch}.tar.gz`;
}

// Termux reports uname -s as Linux, so the wrapper resolves the OS from the
// environment (PREFIX/ANDROID_ROOT) before falling back to process.platform.
export function detectTarget({ env = process.env, platform = process.platform, arch = process.arch } = {}) {
  const os = detectOS(env, platform);
  const goarch = detectArch(arch);
  if (!os) throw new Error(`unsupported platform: ${platform}`);
  if (!goarch) throw new Error(`unsupported architecture: ${arch}`);
  return { os, arch: goarch, asset: assetName(os, goarch) };
}

export function releaseTag(version, override) {
  const v = override && override.trim() ? override.trim() : version;
  return v.startsWith('v') ? v : `v${v}`;
}
