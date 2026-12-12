# Security

wawow's whole point is that it is read-only and keeps your chats encrypted on your Mac. Anything that breaks
that is a security bug, including:

- any code path that can send a message, reaction, read receipt, typing or presence other than "unavailable";
- chat content reaching logs, the audit log, or any network destination other than WhatsApp's servers;
- data readable without the Keychain key;
- a way for message content to escape the `<whatsapp_data>` framing.

**Report privately** via [GitHub security advisories](https://github.com/aysakaysa/wawow/security/advisories/new).
Please don't open a public issue. We aim to reply within a few days.

Out of scope: WhatsApp's own enforcement against unofficial clients (see the disclaimer in the README), and
prompt injection that relies on other tools you have given Claude.
