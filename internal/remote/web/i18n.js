// The languages of the app. The English text is the key: a text missing from
// a language shows in English (TestWebTexts finds them). To add a language:
// its name in LANGS, its texts in TEXTS.

export const LANGS = { en: 'English', fr: 'Français' };

export const TEXTS = {
  fr: {
    'No sound in this browser': 'Pas de son sur ce navigateur',
    'Microphone refused': 'Micro refusé',
    'Microphone taken by another app: tap again': 'Micro coupé par une autre app : touche encore',
    'Message too old: nothing was sent': 'Message trop ancien : rien n\'a été envoyé',
    'Sending the kept message…': 'Envoi du message gardé…',
    'No network: the message will go when it is back': 'Pas de réseau : le message partira au retour',
    'Nothing heard': 'Rien entendu',
    'Voice unavailable': 'Voix indisponible',
    'The agent waits for an answer on the screen: nothing was sent': 'L\'agent attend une réponse à l\'écran : rien n\'a été envoyé',
    'To have Claude speak for the ear: neonmux voice-hook install': 'Pour que Claude te parle vraiment : neonmux voice-hook install',
    'Voice unavailable: the message is kept, trying again soon': 'Voix indisponible : le message est gardé, nouvel essai bientôt',
    'Voice': 'Voix',
    'Transcription': 'Transcription',
    'Voice: {name}, tap to change': 'Voix : {name}, toucher pour changer',
    'Stop': 'Arrêter',
    'Talk': 'Parler',
    'Send': 'Envoyer',
    'Copy': 'Copier',
    'Usage, not set up': 'Consommation, pas configurée',
    'Usage {pill}': 'Consommation {pill}',
    'Show all': 'Tout afficher',
    'Images the agent looked at': 'Images regardées par l\'agent',
    'Fold': 'Replier',
    'Send now': 'Envoyer maintenant',
    'Schedule command': 'Programmer une commande',
    'Resume {app}': 'Reprendre {app}',
    '{app} limit': 'Limite de {app}',
    'resets {at}': 'remise à zéro {at}',
    '{app} hit its usage limit.': '{app} a atteint sa limite d\'utilisation.',
    '{what} at {at} · in {in}{more}': '{what} à {at} · dans {in}{more}',
    'Manage ›': 'Gérer ›',
    'in {in}': 'dans {in}',
    'Cancel': 'Annuler',
    'Connecting…': 'Connexion…',
    'Pair this machine again': 'Appaire de nouveau cette machine',
    'Pair a machine': 'Appairer une machine',
    'Machines': 'Machines',
    'Retry': 'Réessayer',
    'Forget': 'Oublier',
    'OK': 'OK',
    '{name} is not reachable, trying again…': '{name} est injoignable, nouvel essai…',
    '{name} has too many phones connected': 'Trop de téléphones sont connectés à {name}',
    '{name} did not accept this phone': '{name} n\'a pas accepté ce téléphone',
    'Unlock {name}': 'Déverrouiller {name}',
    'Unlock with Face ID': 'Déverrouiller avec Face ID',
    'Lost the connection to {name}': 'Connexion à {name} perdue',
    'Update neonmux on {name}': 'Mets neonmux à jour sur {name}',
    'Open the app at home to update it': 'Ouvre l\'appli chez toi pour la mettre à jour',
    'Reconnecting to {name}…': 'Reconnexion à {name}…',
    'This machine refused the subscription ({why})': 'Cette machine a refusé l\'abonnement ({why})',
    'This terminal is too large to show on the phone': 'Ce terminal est trop grand pour le téléphone',
    'Error: {why}': 'Erreur : {why}',
    '✓ Cancelled': '✓ Annulé',
    '✓ {what} at {at}': '✓ {what} à {at}',
    'Could not open a terminal': 'Impossible d\'ouvrir un terminal',
    'Open neonmux from the home screen to get notifications.': 'Ouvre neonmux depuis l\'écran d\'accueil pour recevoir les notifications.',
    'Update neonmux on {name} to get its notifications.': 'Mets neonmux à jour sur {name} pour recevoir ses notifications.',
    'Encrypted for this phone, carried by Apple\'s push service. Each machine starts once you have connected to it.': 'Chiffrées pour ce téléphone, transmises par le service d\'Apple. Chaque machine en envoie une fois que tu t\'y es connecté.',
    'Notifications are off for this app: iOS Settings, Notifications, neonmux.': 'Les notifications sont coupées pour cette appli : Réglages iOS, Notifications, neonmux.',
    'Could not subscribe: {why}': 'Abonnement impossible : {why}',
    '1 line': '1 ligne',
    '{n} lines': '{n} lignes',
    'No camera available': 'Pas de caméra disponible',
    'This is not a neonmux pairing code': 'Ce n\'est pas un code d\'appairage neonmux',
    'Camera: {why}': 'Caméra : {why}',
    '{name} is not reachable': '{name} est injoignable',
    'The machine': 'La machine',
    'The computer refused the pairing': 'L\'ordinateur a refusé l\'appairage',
    'Pairing cancelled': 'Appairage annulé',
    'Forget {name}? Pair it again to use it.': 'Oublier {name} ? Il faudra l\'appairer de nouveau pour s\'en servir.',
    'When? +5m, 17:21…': 'Quand ? +5m, 17:21…',
    'What to type?': 'Quoi taper ?',
    'Scheduling…': 'Programmation…',
    'No answer from the machine': 'Pas de réponse de la machine',
    'Hold ^C to send it': 'Reste appuyé sur ^C pour l\'envoyer',
    'Same as the phone': 'Comme le téléphone',
    'Details': 'Détails',
    'Follow the desktop': 'Suivre le bureau',
    'just now': 'à l\'instant',
    '{n} min': '{n} min',
    '{n} h': '{n} h',
    '{n} d': '{n} j',
    'permission': 'permission',
    'question': 'question',
    'login': 'connexion',
    'waiting': 'en attente',
    'working': 'au travail',
    'done': 'fini',
    'error': 'erreur',
    'ready': 'prêt',
    '{name} is waiting: {kind}{more}': '{name} attend : {kind}{more}',
    'A terminal': 'Un terminal',
    'Week': 'Semaine',
    '{n} days': '{n} jours',
    '{n} hours': '{n} heures',
    '{n} minutes': '{n} minutes',
    'Context window': 'Contexte',
    '{n}% left': '{n} % restants',
    'of {n} tokens': 'sur {n} tokens',
    '{n}% used': '{n} % utilisés',
    'resets in {in}': 'remise à zéro dans {in}',
    'window over, nothing used since': 'période finie, rien utilisé depuis',
    'Limits as told {in} ago': 'Limites connues il y a {in}',
    'Opening a terminal…': 'Ouverture d\'un terminal…',
    '+ New terminal': '+ Nouveau terminal',
    'garage': 'garage',
    '{n} min ago': 'il y a {n} min',
    '{n} h ago': 'il y a {n} h',
    '{n} d ago': 'il y a {n} j',
    'Addresses': 'Adresses',
    'Port': 'Port',
    'Last address': 'Dernière adresse',
    'Last used': 'Dernière utilisation',
    'Last connection': 'Dernière connexion',
    'Why': 'Pourquoi',
    'Certificate': 'Certificat',
    'Phone id': 'Identifiant du téléphone',
    'worked, {when}': 'réussie, {when}',
    'failed, {when}': 'échouée, {when}',
    'expired {date}': 'expiré le {date}',
    'valid until {date}': 'valable jusqu\'au {date}',
    '{n} KB': '{n} Ko',
    '{n} MB': '{n} Mo',
    'No longer on the machine': 'N\'est plus sur la machine',
    'Too big for the phone': 'Trop gros pour le téléphone',
    'Connection lost, tap to try again': 'Connexion perdue, touche pour réessayer',
    'The file changed, tap to try again': 'Le fichier a changé, touche pour réessayer',
    'Could not be read, tap to try again': 'Lecture impossible, touche pour réessayer',
    'Share': 'Partager',
    '{got} / {size}, tap to cancel': '{got} / {size}, touche pour annuler',
    'Ready, tap to open': 'Prêt, touche pour ouvrir',
    'Not playable here, tap to open': 'Illisible ici, touche pour ouvrir',
    'Reduced image': 'Image réduite',
    'A terminal is already being opened': 'Un terminal est déjà en cours d\'ouverture',
    'Too many new terminals, wait a minute': 'Trop de nouveaux terminaux, attends une minute',
    'Settings': 'Réglages',
    'Continue': 'Continuer',
    'Name of this phone': 'Nom de ce téléphone',
    'Does the code on the computer match?': 'Le code sur l\'ordinateur est-il le même ?',
    'Terminals': 'Terminaux',
    'Redraw': 'Redessiner',
    'Smaller text': 'Texte plus petit',
    'Bigger text': 'Texte plus grand',
    'Smaller': 'Plus petit',
    'Larger': 'Plus grand',
    'Car mode': 'Mode voiture',
    'Leave the car mode': 'Quitter le mode voiture',
    'Reading view': 'Vue de lecture',
    'Scroll to bottom': 'Aller en bas',
    'hold for control C': 'reste appuyé pour contrôle C',
    'left': 'gauche',
    'right': 'droite',
    'up': 'haut',
    'down': 'bas',
    'backspace': 'effacer',
    'enter': 'entrée',
    'shift': 'majuscule',
    'Image': 'Image',
    'Close': 'Fermer',
    'Usage': 'Consommation',
    'Limit detected': 'Limite détectée',
    'Resume at': 'Reprendre à',
    'Or custom schedule': 'Ou à une autre heure',
    'Run at': 'Heure',
    'Command': 'Commande',
    'Pending commands': 'Commandes en attente',
    'Schedule': 'Programmer',
    '+5m, 1h30m, 17:21 (machine time)': '+5m, 1h30m, 17:21 (heure de la machine)',
    'Theme': 'Thème',
    'Font size': 'Taille du texte',
    'Language': 'Langue',
    'Slide between terminals': 'Glisser entre les terminaux',
    'Notify when an agent is waiting': 'Prévenir quand un agent attend',
    'Connect': 'Se connecter',
  },
};

let lang = 'en';

// pickLang is the language to show: the one chosen in the settings, else the
// first of the phone's that the app has, else English.
export function pickLang(chosen, phone) {
  for (const l of [chosen, ...(phone || [])]) {
    const k = String(l || '').toLowerCase().split('-')[0];
    if (Object.hasOwn(LANGS, k)) return k;
  }
  return 'en';
}

export function setLang(l) { lang = l; }
export function currentLang() { return lang; }

// tr is text in the current language, its {names} replaced by vars.
export function tr(text, vars = {}) {
  const texts = TEXTS[lang];
  const t = texts && Object.hasOwn(texts, text) ? texts[text] : text;
  return t.replace(/\{(\w+)\}/g, (all, k) => (Object.hasOwn(vars, k) ? String(vars[k]) : all));
}

const ATTRS = ['aria-label', 'placeholder'];

// translatePage puts the texts of index.html in the current language. Once,
// before anything else is written in the page.
export function translatePage(root) {
  document.documentElement.lang = lang;
  if (lang === 'en') return;
  const w = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  while (w.nextNode()) {
    const s = w.currentNode.data, k = s.trim();
    if (k) w.currentNode.data = s.replace(k, () => tr(k));
  }
  for (const a of ATTRS) {
    for (const e of root.querySelectorAll(`[${a}]`)) e.setAttribute(a, tr(e.getAttribute(a)));
  }
}

// The choice is kept on the phone; '' follows the phone's language.
const KEY = 'nmx_lang';
export function langChoice() {
  try { return localStorage.getItem(KEY) || ''; } catch { return ''; }
}
export function chooseLang(l) {
  try { localStorage.setItem(KEY, l); } catch { /* private mode: not kept */ }
}

// The browser only: node has a navigator too, and its tests are in English.
if (typeof document !== 'undefined') setLang(pickLang(langChoice(), navigator.languages));
