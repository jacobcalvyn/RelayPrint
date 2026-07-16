import { execFileSync } from "node:child_process";
import { join } from "node:path";

export default async function afterPack(context) {
  if (context.electronPlatformName !== "darwin") return;

  const productName = context.packager.appInfo.productFilename;
  const infoPlist = join(context.appOutDir, `${productName}.app`, "Contents", "Info.plist");

  execFileSync("/usr/bin/plutil", [
    "-replace",
    "NSAppTransportSecurity.NSAllowsArbitraryLoads",
    "-bool",
    "NO",
    infoPlist,
  ]);

  execFileSync("/usr/bin/plutil", [
    "-replace",
    "NSLocalNetworkUsageDescription",
    "-string",
    "RelayPrint discovers authorized computers and shares printers on your local network.",
    infoPlist,
  ]);
  execFileSync("/usr/bin/plutil", [
    "-replace",
    "NSBonjourServices",
    "-json",
    '["_relayprint._tcp"]',
    infoPlist,
  ]);

  for (const unusedPermission of [
    "NSAudioCaptureUsageDescription",
    "NSBluetoothAlwaysUsageDescription",
    "NSBluetoothPeripheralUsageDescription",
    "NSCameraUsageDescription",
    "NSMicrophoneUsageDescription",
  ]) {
    try {
      execFileSync("/usr/bin/plutil", ["-remove", unusedPermission, infoPlist]);
    } catch {
      // Electron versions differ in their default permission descriptions.
    }
  }
}
