// Settings reachable with CFG=<name>,<value>. Mirror of the table in the
// CA2RXU iGate firmware (src/remote_config.cpp, branch experiment/lora-ota).
export const REMOTE_SETTINGS = [
  { name: 'tacticalCallsign', section: 'Station', label: "Tactical callsign", kind: 'text', maxLength: 9 },
  { name: 'personalNote', section: 'Station', label: "Personal note", kind: 'text', maxLength: 120 },
  { name: 'blacklist', section: 'Station', label: "Blacklist", kind: 'text', maxLength: 200 },
  { name: 'startupDelay', section: 'Station', label: "Startup delay (minutes)", kind: 'int', min: 0, max: 3600 },
  { name: 'other.rememberStationTime', section: 'Station', label: "Remember station time (minutes)", kind: 'int', min: 1, max: 1440 },
  { name: 'other.rebootMode', section: 'Station', label: "Periodic reboot", kind: 'bool', min: 0, max: 1 },
  { name: 'other.rebootModeTime', section: 'Station', label: "Periodic reboot interval (hours)", kind: 'int', min: 0, max: 10080 },
  { name: 'rxtEnabled', section: 'Station', label: "RXT relay telemetry", kind: 'bool', min: 0, max: 1 },
  { name: 'beacon.latitude', section: 'Beacon', label: "Latitude", kind: 'number', min: -90, max: 90 },
  { name: 'beacon.longitude', section: 'Beacon', label: "Longitude", kind: 'number', min: -180, max: 180 },
  { name: 'beacon.comment', section: 'Beacon', label: "Beacon comment", kind: 'text', maxLength: 120 },
  { name: 'beacon.interval', section: 'Beacon', label: "Beacon interval (minutes)", kind: 'int', min: 1, max: 1440 },
  { name: 'beacon.overlay', section: 'Beacon', label: "Symbol table / overlay", kind: 'text', maxLength: 1 },
  { name: 'beacon.symbol', section: 'Beacon', label: "Symbol", kind: 'text', maxLength: 1 },
  { name: 'beacon.path', section: 'Beacon', label: "Beacon path", kind: 'text', maxLength: 40 },
  { name: 'beacon.sendViaAPRSIS', section: 'Beacon', label: "Send beacon via APRS-IS", kind: 'bool', min: 0, max: 1 },
  { name: 'beacon.sendViaRF', section: 'Beacon', label: "Send beacon via RF", kind: 'bool', min: 0, max: 1 },
  { name: 'beacon.beaconFreq', section: 'Beacon', label: "LoRa beacon frequency", kind: 'int', min: 0, max: 1, options: [{value: 0, label: "Beacon on Rx freq"}, {value: 1, label: "Beacon on Tx freq"}] },
  { name: 'beacon.statusActive', section: 'Beacon', label: "Send status at each boot", kind: 'bool', min: 0, max: 1 },
  { name: 'beacon.statusPacket', section: 'Beacon', label: "Status text", kind: 'text', maxLength: 62 },
  { name: 'beacon.gpsActive', section: 'Beacon', label: "Send real-GPS beacon", kind: 'bool', min: 0, max: 1 },
  { name: 'beacon.ambiguityLevel', section: 'Beacon', label: "Position ambiguity", kind: 'int', min: 0, max: 3, options: [{value: 0, label: "No ambiguity"}, {value: 1, label: "~110 m"}, {value: 2, label: "~1.1 km"}, {value: 3, label: "~11 km"}] },
  { name: 'aprs_is.active', section: 'APRS-IS', label: "Enable APRS-IS connection", kind: 'bool', min: 0, max: 1 },
  { name: 'aprs_is.server', section: 'APRS-IS', label: "Server", kind: 'text', maxLength: 64 },
  { name: 'aprs_is.port', section: 'APRS-IS', label: "Port", kind: 'int', min: 1, max: 65535 },
  { name: 'aprs_is.filter', section: 'APRS-IS', label: "Filter", kind: 'text', maxLength: 120 },
  { name: 'aprs_is.messagesToRF', section: 'APRS-IS', label: "Gate APRS-IS messages to RF", kind: 'bool', min: 0, max: 1 },
  { name: 'aprs_is.objectsToRF', section: 'APRS-IS', label: "Gate APRS-IS objects to RF", kind: 'bool', min: 0, max: 1 },
  { name: 'digi.mode', section: 'Digipeater', label: "Repeater mode", kind: 'int', min: 0, max: 3, options: [{value: 0, label: "Off"}, {value: 1, label: "WIDE1 (fill-in) digi"}, {value: 2, label: "Regional aliases (+WIDE1) digi"}, {value: 3, label: "Own callsign path digi"}] },
  { name: 'digi.ecoMode', section: 'Digipeater', label: "Eco mode", kind: 'int', min: 0, max: 2, options: [{value: 0, label: "Off (normal)"}, {value: 1, label: "Ultra eco (sleep till packet Rx)"}, {value: 2, label: "Off, Wi-Fi AP disabled"}] },
  { name: 'digi.backupDigiMode', section: 'Digipeater', label: "Backup digipeater mode", kind: 'bool', min: 0, max: 1 },
  { name: 'digi.regionalAliases', section: 'Digipeater', label: "Regional alias bases", kind: 'text', maxLength: 60 },
  { name: 'digi.regionalMaxHops', section: 'Digipeater', label: "Maximum regional hops", kind: 'int', min: 1, max: 9 },
  { name: 'lora.rxFreq', section: 'LoRa', label: "Rx frequency (Hz)", kind: 'int', min: 137000000, max: 1020000000, link: true },
  { name: 'lora.rxSpreadingFactor', section: 'LoRa', label: "Rx spreading factor", kind: 'int', min: 5, max: 12, link: true, options: [{value: 5, label: "SF5"}, {value: 6, label: "SF6"}, {value: 7, label: "SF7"}, {value: 8, label: "SF8"}, {value: 9, label: "SF9"}, {value: 10, label: "SF10"}, {value: 11, label: "SF11"}, {value: 12, label: "SF12"}] },
  { name: 'lora.rxCodingRate4', section: 'LoRa', label: "Rx coding rate", kind: 'int', min: 5, max: 8, link: true, options: [{value: 5, label: "4/5"}, {value: 6, label: "4/6"}, {value: 7, label: "4/7"}, {value: 8, label: "4/8"}] },
  { name: 'lora.rxSignalBandwidth', section: 'LoRa', label: "Rx signal bandwidth", kind: 'int', min: 7800, max: 500000, link: true, options: [{value: 62500, label: "62.5 kHz"}, {value: 125000, label: "125 kHz"}, {value: 250000, label: "250 kHz"}, {value: 500000, label: "500 kHz"}] },
  { name: 'lora.txFreq', section: 'LoRa', label: "Tx frequency (Hz)", kind: 'int', min: 137000000, max: 1020000000, link: true },
  { name: 'lora.txSpreadingFactor', section: 'LoRa', label: "Tx spreading factor", kind: 'int', min: 5, max: 12, link: true, options: [{value: 5, label: "SF5"}, {value: 6, label: "SF6"}, {value: 7, label: "SF7"}, {value: 8, label: "SF8"}, {value: 9, label: "SF9"}, {value: 10, label: "SF10"}, {value: 11, label: "SF11"}, {value: 12, label: "SF12"}] },
  { name: 'lora.txCodingRate4', section: 'LoRa', label: "Tx coding rate", kind: 'int', min: 5, max: 8, link: true, options: [{value: 5, label: "4/5"}, {value: 6, label: "4/6"}, {value: 7, label: "4/7"}, {value: 8, label: "4/8"}] },
  { name: 'lora.txSignalBandwidth', section: 'LoRa', label: "Tx signal bandwidth", kind: 'int', min: 7800, max: 500000, link: true, options: [{value: 62500, label: "62.5 kHz"}, {value: 125000, label: "125 kHz"}, {value: 250000, label: "250 kHz"}, {value: 500000, label: "500 kHz"}] },
  { name: 'lora.power', section: 'LoRa', label: "Power (dBm)", kind: 'int', min: 0, max: 30, link: true },
  { name: 'lora.cadActive', section: 'LoRa', label: "Enable CAD", kind: 'bool', min: 0, max: 1 },
  { name: 'lora.txFormat', section: 'LoRa', label: "Tx frame format", kind: 'int', min: 0, max: 2, options: [{value: 0, label: "Text (standard)"}, {value: 1, label: "Native (draft 0, test only)"}, {value: 2, label: "Text and native"}] },
  { name: 'display.alwaysOn', section: 'Display', label: "Always on", kind: 'bool', min: 0, max: 1 },
  { name: 'display.timeout', section: 'Display', label: "Display timeout (seconds)", kind: 'int', min: 0, max: 3600 },
  { name: 'display.turn180', section: 'Display', label: "Turn 180\u00b0", kind: 'bool', min: 0, max: 1 },
  { name: 'battery.sendInternalVoltage', section: 'Battery', label: "Send internal voltage", kind: 'bool', min: 0, max: 1 },
  { name: 'battery.monitorInternalVoltage', section: 'Battery', label: "Monitor internal voltage health", kind: 'bool', min: 0, max: 1 },
  { name: 'battery.internalSleepVoltage', section: 'Battery', label: "Internal sleep voltage (V)", kind: 'number', min: 0, max: 30 },
  { name: 'battery.sendExternalVoltage', section: 'Battery', label: "Send external voltage", kind: 'bool', min: 0, max: 1 },
  { name: 'battery.useExternalI2CSensor', section: 'Battery', label: "Use external I2C voltage sensor", kind: 'bool', min: 0, max: 1 },
  { name: 'battery.externalVoltagePin', section: 'Battery', label: "External voltage pin", kind: 'int', min: 0, max: 48 },
  { name: 'battery.voltageDividerR1', section: 'Battery', label: "External voltage divider R1", kind: 'number', min: 0, max: 10000000 },
  { name: 'battery.voltageDividerR2', section: 'Battery', label: "External voltage divider R2", kind: 'number', min: 0, max: 10000000 },
  { name: 'battery.monitorExternalVoltage', section: 'Battery', label: "Monitor external voltage health", kind: 'bool', min: 0, max: 1 },
  { name: 'battery.externalSleepVoltage', section: 'Battery', label: "External sleep voltage (V)", kind: 'number', min: 0, max: 30 },
  { name: 'battery.sendVoltageAsTelemetry', section: 'Battery', label: "Send voltage as telemetry", kind: 'bool', min: 0, max: 1 },
  { name: 'wxsensor.active', section: 'Weather sensor', label: "Enable weather sensor", kind: 'bool', min: 0, max: 1 },
  { name: 'wxsensor.heightCorrection', section: 'Weather sensor', label: "Height correction (m)", kind: 'int', min: -1000, max: 9000 },
  { name: 'wxsensor.temperatureCorrection', section: 'Weather sensor', label: "Temperature correction (\u00b0C)", kind: 'number', min: -50, max: 50 },
  { name: 'syslog.active', section: 'Syslog', label: "Enable syslog", kind: 'bool', min: 0, max: 1 },
  { name: 'syslog.server', section: 'Syslog', label: "Server", kind: 'text', maxLength: 64 },
  { name: 'syslog.port', section: 'Syslog', label: "Port", kind: 'int', min: 1, max: 65535 },
  { name: 'syslog.logBeaconOverTCPIP', section: 'Syslog', label: "Log beacon over TCP/IP", kind: 'bool', min: 0, max: 1 },
  { name: 'tnc.enableServer', section: 'TNC', label: "Enable TNC server (port 8001)", kind: 'bool', min: 0, max: 1 },
  { name: 'tnc.enableSerial', section: 'TNC', label: "Enable serial port", kind: 'bool', min: 0, max: 1 },
  { name: 'tnc.acceptOwn', section: 'TNC', label: "Accept own frames via TNC", kind: 'bool', min: 0, max: 1 },
  { name: 'tnc.aprsBridgeActive', section: 'TNC', label: "Enable APRS bridge", kind: 'bool', min: 0, max: 1 },
  { name: 'tnc.kissProtocol', section: 'TNC', label: "Communications protocol", kind: 'bool', min: 0, max: 1, options: [{value: 0, label: "TNC2"}, {value: 1, label: "KISS"}] },
  { name: 'ntp.server', section: 'NTP', label: "NTP server", kind: 'text', maxLength: 64 },
  { name: 'ntp.gmtCorrection', section: 'NTP', label: "GMT time correction (hours)", kind: 'number', min: -14, max: 14 },
  { name: 'ntp.timezone', section: 'NTP', label: "Time zone", kind: 'text', maxLength: 64 },
  { name: 'mqtt.active', section: 'MQTT', label: "Enable MQTT", kind: 'bool', min: 0, max: 1 },
  { name: 'mqtt.server', section: 'MQTT', label: "Server", kind: 'text', maxLength: 64 },
  { name: 'mqtt.topic', section: 'MQTT', label: "Topic", kind: 'text', maxLength: 64 },
  { name: 'mqtt.port', section: 'MQTT', label: "Port", kind: 'int', min: 1, max: 65535 },
  { name: 'mqtt.beaconOverMqtt', section: 'MQTT', label: "Send (also) iGate beacon", kind: 'bool', min: 0, max: 1 },
  { name: 'wifi.autoAP.enabled', section: 'Wi-Fi', label: "Enable auto AP", kind: 'bool', min: 0, max: 1 },
  { name: 'wifi.autoAP.timeout', section: 'Wi-Fi', label: "Wi-Fi AP timeout (minutes)", kind: 'int', min: 0, max: 3600 },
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

// Firmware version in a station's answer to ?APRSV, or null for any other
// text. ota is the OTA release as [major, minor], null without radio OTA.
export function firmwareVersion(text) {
  const version = /^CA2RXU_LoRa_iGate v(\S+)/i.exec(String(text ?? ''))?.[1];
  if (!version) return null;
  const ota = /-OTA(\d+)\.(\d+)/i.exec(version);
  return { version, ota: ota ? [Number(ota[1]), Number(ota[2])] : null };
}

// Older firmware answers AUTH FAILED to KEY=, although the command key is good.
export function acceptsSigningKey(firmware) {
  if (!firmware?.ota) return false;
  const [major, minor] = firmware.ota;
  return major > 2 || (major === 2 && minor >= 4);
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

export const REMOTE_SECTIONS = [...new Set(REMOTE_SETTINGS.map((s) => s.section))];

// Text to send for a value chosen in the panel: booleans and lists send
// their number, other settings what was typed.
export function valueText(setting, value) {
  if (setting.kind === 'bool') return value === true || value === '1' || value === 1 ? '1' : '0';
  return String(value ?? '');
}

// The value shown in a station answer "<name>=<value>", or null.
export function answerValue(setting, text) {
  const clean = String(text ?? '').replace(/\s*\*[a-z]{2}\*\s*$/, '');
  const prefix = `${setting.name}=`.toLowerCase();
  if (!clean.toLowerCase().startsWith(prefix)) return null;
  return clean.slice(prefix.length).replace(/ LINK AFTER COMMIT\+RESTART$/, '');
}

// What the station still has to be told about its settings, deduced from the
// messages of one conversation, any order:
//   unsaved   settings changed in memory and not written by COMMIT
//   confirm   a saved radio change waits for RESTART, then CFG=CONFIRM
// A read answers like a write, so a change counts only if it was sent.
export function settingsState(list) {
  const sent = new Set(), unsaved = new Set();
  let confirm = false;
  for (const m of [...list].sort((a, b) => a.id - b.id)) {
    const text = String(m.text ?? '');
    if (m.direction === 'out') {
      const write = /^!RC1:[^:]+:[^:]+:CFG=([^:,+]+)\+?,([^:]*):/i.exec(text);
      if (write && write[2] !== '?') sent.add(write[1].toLowerCase());
      continue;
    }
    const answer = text.replace(/\s*\*[a-z]{2}\*\s*$/, '');
    const name = /^([A-Za-z0-9_.]+)=/.exec(answer)?.[1].toLowerCase();
    if (name && sent.delete(name)) unsaved.add(findSetting(name)?.label ?? name);
    else if (/^new config saved/i.test(answer)) {
      unsaved.clear();
      if (/radio link after restart/i.test(answer)) confirm = true;
    } else if (/^restarting$/i.test(answer)) unsaved.clear();
    else if (answer === 'CFG RESTART FIRST') confirm = true;
    else if (answer === 'CFG CONFIRMED' || answer === 'CFG NOTHING TO CONFIRM') confirm = false;
  }
  return { unsaved: [...unsaved], confirm };
}
