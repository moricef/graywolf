// Settings reachable with CFG=<name>,<value>. Mirror of the table in the
// CA2RXU iGate firmware (src/remote_config.cpp, branch experiment/lora-ota).
export const REMOTE_SETTINGS = [
  { name: 'tacticalCallsign', kind: 'text', maxLength: 9 },
  { name: 'personalNote', kind: 'text', maxLength: 120 },
  { name: 'blacklist', kind: 'text', maxLength: 200 },
  { name: 'startupDelay', kind: 'int', min: 0, max: 3600 },
  { name: 'other.rememberStationTime', kind: 'int', min: 1, max: 1440 },
  { name: 'other.rebootMode', kind: 'bool', min: 0, max: 1 },
  { name: 'other.rebootModeTime', kind: 'int', min: 0, max: 10080 },
  { name: 'rxtEnabled', kind: 'bool', min: 0, max: 1 },
  { name: 'beacon.latitude', kind: 'number', min: -90, max: 90 },
  { name: 'beacon.longitude', kind: 'number', min: -180, max: 180 },
  { name: 'beacon.comment', kind: 'text', maxLength: 120 },
  { name: 'beacon.interval', kind: 'int', min: 1, max: 1440 },
  { name: 'beacon.overlay', kind: 'text', maxLength: 1 },
  { name: 'beacon.symbol', kind: 'text', maxLength: 1 },
  { name: 'beacon.path', kind: 'text', maxLength: 40 },
  { name: 'beacon.sendViaAPRSIS', kind: 'bool', min: 0, max: 1 },
  { name: 'beacon.sendViaRF', kind: 'bool', min: 0, max: 1 },
  { name: 'beacon.beaconFreq', kind: 'int', min: 1, max: 100 },
  { name: 'beacon.statusActive', kind: 'bool', min: 0, max: 1 },
  { name: 'beacon.statusPacket', kind: 'text', maxLength: 62 },
  { name: 'beacon.gpsActive', kind: 'bool', min: 0, max: 1 },
  { name: 'beacon.ambiguityLevel', kind: 'int', min: 0, max: 3 },
  { name: 'aprs_is.active', kind: 'bool', min: 0, max: 1 },
  { name: 'aprs_is.server', kind: 'text', maxLength: 64 },
  { name: 'aprs_is.port', kind: 'int', min: 1, max: 65535 },
  { name: 'aprs_is.filter', kind: 'text', maxLength: 120 },
  { name: 'aprs_is.messagesToRF', kind: 'bool', min: 0, max: 1 },
  { name: 'aprs_is.objectsToRF', kind: 'bool', min: 0, max: 1 },
  { name: 'digi.mode', kind: 'int', min: 0, max: 3 },
  { name: 'digi.ecoMode', kind: 'int', min: 0, max: 2 },
  { name: 'digi.backupDigiMode', kind: 'bool', min: 0, max: 1 },
  { name: 'digi.regionalAliases', kind: 'text', maxLength: 60 },
  { name: 'digi.regionalMaxHops', kind: 'int', min: 1, max: 9 },
  { name: 'lora.rxActive', kind: 'bool', min: 0, max: 1, link: true },
  { name: 'lora.rxFreq', kind: 'int', min: 137000000, max: 1020000000, link: true },
  { name: 'lora.rxSpreadingFactor', kind: 'int', min: 5, max: 12, link: true },
  { name: 'lora.rxCodingRate4', kind: 'int', min: 5, max: 8, link: true },
  { name: 'lora.rxSignalBandwidth', kind: 'int', min: 7800, max: 500000, link: true },
  { name: 'lora.txFreq', kind: 'int', min: 137000000, max: 1020000000, link: true },
  { name: 'lora.txSpreadingFactor', kind: 'int', min: 5, max: 12, link: true },
  { name: 'lora.txCodingRate4', kind: 'int', min: 5, max: 8, link: true },
  { name: 'lora.txSignalBandwidth', kind: 'int', min: 7800, max: 500000, link: true },
  { name: 'lora.power', kind: 'int', min: 0, max: 30, link: true },
  { name: 'lora.cadActive', kind: 'bool', min: 0, max: 1 },
  { name: 'lora.txFormat', kind: 'int', min: 0, max: 2 },
  { name: 'display.alwaysOn', kind: 'bool', min: 0, max: 1 },
  { name: 'display.timeout', kind: 'int', min: 0, max: 3600 },
  { name: 'display.turn180', kind: 'bool', min: 0, max: 1 },
  { name: 'battery.sendInternalVoltage', kind: 'bool', min: 0, max: 1 },
  { name: 'battery.monitorInternalVoltage', kind: 'bool', min: 0, max: 1 },
  { name: 'battery.internalSleepVoltage', kind: 'number', min: 0, max: 30 },
  { name: 'battery.sendExternalVoltage', kind: 'bool', min: 0, max: 1 },
  { name: 'battery.useExternalI2CSensor', kind: 'bool', min: 0, max: 1 },
  { name: 'battery.externalVoltagePin', kind: 'int', min: 0, max: 48 },
  { name: 'battery.voltageDividerR1', kind: 'number', min: 0, max: 10000000 },
  { name: 'battery.voltageDividerR2', kind: 'number', min: 0, max: 10000000 },
  { name: 'battery.monitorExternalVoltage', kind: 'bool', min: 0, max: 1 },
  { name: 'battery.externalSleepVoltage', kind: 'number', min: 0, max: 30 },
  { name: 'battery.sendVoltageAsTelemetry', kind: 'bool', min: 0, max: 1 },
  { name: 'wxsensor.active', kind: 'bool', min: 0, max: 1 },
  { name: 'wxsensor.heightCorrection', kind: 'int', min: -1000, max: 9000 },
  { name: 'wxsensor.temperatureCorrection', kind: 'number', min: -50, max: 50 },
  { name: 'syslog.active', kind: 'bool', min: 0, max: 1 },
  { name: 'syslog.server', kind: 'text', maxLength: 64 },
  { name: 'syslog.port', kind: 'int', min: 1, max: 65535 },
  { name: 'syslog.logBeaconOverTCPIP', kind: 'bool', min: 0, max: 1 },
  { name: 'tnc.enableServer', kind: 'bool', min: 0, max: 1 },
  { name: 'tnc.enableSerial', kind: 'bool', min: 0, max: 1 },
  { name: 'tnc.acceptOwn', kind: 'bool', min: 0, max: 1 },
  { name: 'tnc.aprsBridgeActive', kind: 'bool', min: 0, max: 1 },
  { name: 'tnc.kissProtocol', kind: 'bool', min: 0, max: 1 },
  { name: 'ntp.server', kind: 'text', maxLength: 64 },
  { name: 'ntp.gmtCorrection', kind: 'number', min: -14, max: 14 },
  { name: 'ntp.timezone', kind: 'text', maxLength: 64 },
  { name: 'mqtt.active', kind: 'bool', min: 0, max: 1 },
  { name: 'mqtt.server', kind: 'text', maxLength: 64 },
  { name: 'mqtt.topic', kind: 'text', maxLength: 64 },
  { name: 'mqtt.port', kind: 'int', min: 1, max: 65535 },
  { name: 'mqtt.beaconOverMqtt', kind: 'bool', min: 0, max: 1 },
  { name: 'wifi.autoAP.enabled', kind: 'bool', min: 0, max: 1 },
  { name: 'wifi.autoAP.timeout', kind: 'int', min: 0, max: 3600 },
];

// The signed envelope !RC1:A:<counter>:<command>:<16-character tag> must
// fit the 67 characters of an APRS message: 42 characters minus the
// counter length are left for the command. 38 covers counters of up to
// four base-36 digits.
export const MAX_COMMAND_LENGTH = 38;

export function findSetting(name) {
  const wanted = String(name ?? '').toLowerCase();
  return REMOTE_SETTINGS.find((s) => s.name.toLowerCase() === wanted) ?? null;
}

export function readCommand(name) {
  return `CFG=${name.toUpperCase()},?`;
}

// Signed commands that set `value`. A text longer than one command is
// split: CFG=<name>,<first part> then CFG=<name>+,<next part>. A part
// never ends with a space, because the command is trimmed before signing.
export function setCommands(setting, value) {
  const name = setting.name.toUpperCase();
  let text = String(value ?? '');
  if (setting.kind !== 'text') return [`CFG=${name},${text.trim()}`];
  if (/[:{}|~]/.test(text)) throw new Error('Text cannot contain : { } | or ~');
  if ([...text].some((c) => c < ' ' || c > '~')) throw new Error('Text must be printable ASCII');
  text = text.replace(/\s+$/, '');
  if (text.length > setting.maxLength) throw new Error(`At most ${setting.maxLength} characters`);
  const commands = [];
  let first = true;
  do {
    const head = first ? `CFG=${name},` : `CFG=${name}+,`;
    const room = MAX_COMMAND_LENGTH - head.length;
    if (room < 1) throw new Error('Setting name too long for a command');
    let part = text.slice(0, room);
    if (part.length < text.length) {
      const trimmed = part.replace(/\s+$/, '');
      if (trimmed.length > 0) part = trimmed;
    }
    commands.push(head + part);
    text = text.slice(part.length);
    first = false;
  } while (text.length > 0);
  return commands;
}

// FNV-1a 32 bits, as the firmware reports it for long text values.
export function fingerprint(text) {
  let hash = 0x811c9dc5;
  for (const ch of String(text)) {
    hash ^= ch.charCodeAt(0);
    hash = Math.imul(hash, 0x01000193) >>> 0;
  }
  return hash.toString(16).toUpperCase().padStart(8, '0');
}

// The two signed commands that install an operator public key (43
// Base64URL characters) in an empty key slot of the station.
export function signingKeyCommands(slot, keyId, publicKey) {
  const key = String(publicKey ?? '').trim();
  if (!/^[A-Za-z0-9_-]{43}$/.test(key)) throw new Error('Public key must be 43 Base64URL characters');
  if (slot !== 1 && slot !== 2) throw new Error('Slot must be 1 or 2');
  if (!Number.isInteger(keyId) || keyId < 1 || keyId > 255) throw new Error('Key id must be 1 to 255');
  return [`KEY=${slot},${keyId},A,${key.slice(0, 22)}`, `KEY=${slot},${keyId},B,${key.slice(22)}`];
}
