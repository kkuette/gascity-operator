#!/usr/bin/env python3
# Reference commit: 855b9796fa22b1ada3d40a2d5dbd9a87c0689cbf
"""Cliquet d'entretien : par fichier, les comptes d'un dépôt ne montent pas (règle 9 des règles de code propre).

Le dépôt versionne un fichier de comptes, la RÉFÉRENCE (`entretien/comptes.json` par défaut). Ce script mesure, compare,
et sort en 1 dès qu'un compte monte. Python 3.9 au moins, stdlib seule, `git` pour la liste des fichiers suivis ; il ne
parle à aucun réseau.

    python3 cliquet.py                                  compare les tailles à la référence
    python3 cliquet.py --sortie-outil NOM=FICHIER       … et les fautes d'un outil (une par ligne, « chemin:… »)
    python3 cliquet.py --comptes NOM=FICHIER.json       … ou des comptes déjà faits ({"chemin": entier})
    python3 cliquet.py --version-outil NOM=VERSION      … et la version de l'outil qui a compté NOM
    python3 cliquet.py --base BASE.json --branche-principale REF [--entretien]   … et garde la référence contre celle de REF
    python3 cliquet.py … --ecrire                       resserre la référence sur les comptes mesurés (MR d'entretien)
    python3 cliquet.py --deplacer ANCIEN NOUVEAU        suit un fichier compté qui change de chemin

LA RÉFÉRENCE. `{"format": 1, "mesures": {NOM: {...}}}`. Une mesure a un `type` :
  - `lignes` ou `octets` : la taille des fichiers suivis par git dont le chemin ou le nom répond à un motif de `fichiers`
    (et à aucun de `sauf`), comptée SEULEMENT au-dessus de `seuil`. Un fichier compté ne grossit plus tant qu'il reste dans
    la mesure ; un fichier absent des comptes reste sous le seuil. Le seuil et les motifs vivent ici, pas dans la ligne de
    commande du job : relever un seuil est une modification de la référence, donc gardée.
  - `outil` : des comptes venus d'un outil que le job a lancé (code mort, duplication, analyse du shell…). Sa sortie est lue
    sans couleurs, une faute par ligne `chemin:…` (le plus long préfixe qui est un fichier suivi ; chemin relatif à la racine,
    ou absolu). Les lignes vides et celles qui répondent à un motif de `ignorer` (bannière, total, note : `fnmatch` sur la
    ligne entière) ne comptent pas ; toute autre ligne qui ne désigne aucun fichier suivi fait sortir en 2. `version` est la
    version de l'outil qui a compté : `--version-outil` la donne, `--ecrire` l'écrit, un changement est dit sans faire échouer.
`comptes` = {chemin: entier}. Une mesure écrite à la main sans `comptes` attend son relevé initial (`--ecrire`).
Clés admises : le document a `format` et `mesures` ; une mesure de taille a `type`, `seuil` (entier >= 0), `fichiers`
(liste non vide de motifs), `sauf` (liste de motifs) et `comptes` ; une mesure d'outil a `type`, `comptes`, `version` et
`ignorer`. Toute autre clé, ou une clé mal typée, est refusée en nommant la mesure et la clé (sortie 2).

IL ÉCHOUE (1) quand un compte monte, quand un fichier absent des comptes en a un (un fichier neuf naît sous le seuil, ou
se découpe en MR d'entretien), quand une entrée désigne un fichier qui n'est plus suivi (« périmée » : tolérée, elle servirait de crédit à un
autre fichier ; `--ecrire` la retire, une MR ordinaire peut la retirer), ou quand la garde refuse la référence. IL PASSE
quand un compte baisse : il le dit, et la MR d'entretien suivante resserre. Un fichier suivi mais absent de la copie de
travail n'est pas périmé : il baisse.

LA GARDE (`--base` et `--branche-principale`, toujours ensemble : sans l'un ou l'autre, ou si REF ne se résout pas, ou si
`--base` n'est pas le fichier de REF, la sortie est 2 ; la garde n'est jamais sautée). Elle lit l'arbre git de REF et celui
de la branche (l'index), jamais la copie de travail. La référence ne se modifie que dans une MR d'entretien (`--entretien`,
que le job pose d'après le label de la MR), et à la baisse. Dans une MR ordinaire, deux changements passent : le déplacement
d'un fichier à compte égal (l'origine suivie sur REF et supprimée de la branche, la cible absente de REF, suivie et comptée
par la mesure) et le retrait de l'entrée d'un fichier qui n'est plus suivi, sauf quand son contenu réapparaît sous un chemin
sans entrée, aucune copie de ce contenu n'en portant (renommage pur : refusé). Un fichier renommé hors des motifs de sa
mesure ET modifié sort du cliquet sans bruit : la relecture lit tout retrait d'entrée. En entretien, la définition d'une
mesure existante ne change que dans le sens qui resserre, vérifié lettre pour lettre : `type` inchangé, `seuil` qui ne monte
pas, motifs de `fichiers` tous conservés, motifs de `sauf` ou d'`ignorer` tous déjà là ; `version` est libre. Cela vaut
aussi pour le relevé initial d'une mesure que REF porte sans `comptes`. Une mesure absente de REF est nouvelle et se définit
librement. Une entrée neuve n'est admise que pour un fichier que la MR ne modifie pas (même blob que sur REF) et au plus à
son compte mesuré maintenant. Le DÉCOUPAGE : en entretien, sur une mesure de taille, l'entrée d'un fichier neuf (suivi,
absent de l'arbre de REF) est admise sous quatre bornes cumulées : au plus la plus grande baisse d'un fichier de la mesure
(la baisse part du compte du fichier sur REF quand l'entrée de REF est au-dessus : un mou non resserré n'est pas une baisse ;
hors entrée périmée de REF, dont aucun fichier ne porte le compte, et hors origine d'un déplacement) ; la somme des morceaux au
plus la somme des baisses ; un total de la mesure
qui ne monte pas, sans tolérance (un en-tête ajouté qui le fait monter d'une ligne fait sortir un morceau de plus sous le
seuil) ; au plus son compte mesuré. Un gros fichier se découpe ainsi par étapes, en plusieurs MR d'entretien. Jamais pour une
mesure d'outil : une faute n'est pas une masse qui se découpe. La garde juge des comptes, sans historique : elle ne sait pas
de quel fichier vient un morceau. Jamais, même en entretien : un compte ou un seuil qui monte, un type changé, une mesure
retirée, un fichier modifié qui reçoit un compte, un fichier neuf qui en reçoit un hors de ces bornes, une mesure relevée
qui redevient « sans relevé ». Le verdict de la
garde passe avant tout autre : sur un refus, la sortie est 1 et ni hausse ni baisse n'est dite.

`--ecrire` et `--deplacer` écrivent la référence : ils ne se combinent ni entre eux ni avec la garde. `--ecrire` NE FAIT QUE
RESSERRER : il refuse quand un compte monte ou qu'un fichier neuf en a un, sinon il servirait à contourner le contrôle. Il
ajoute une mesure d'outil donnée pour la première fois, et fait le relevé initial d'une mesure sans `comptes`. `--deplacer`
refuse (2) une cible que la mesure de taille ne compte pas (le fichier y sortirait du cliquet).

Sortie : 0 rien ne monte ; 1 un compte monte ou la garde refuse ; 2 le contrôle n'a pas pu se faire (référence illisible ou
invalide, fichier illisible, mesure d'outil non fournie, garde incomplète ou sans objet, option inconnue, git absent, erreur
inattendue) : jamais une trace Python. Un outil qui n'a pas tourné ne doit jamais ressembler à un outil sans faute. La
référence s'écrit d'un bloc (fichier temporaire puis `os.replace`) : une panne d'écriture la laisse telle qu'elle était.

Règles de fond : le compte est par fichier ; l'écriture ne fait que resserrer ; un fichier compté qui change de chemin garde
son compte, à compte égal. Ce script a un seul dépôt propriétaire. Une copie dans un autre dépôt porte, juste après le
shebang, une seule ligne qui dit le commit d'où elle vient, et rien d'autre ne la distingue de l'original.
"""
from __future__ import annotations

import argparse
import contextlib
import fnmatch
import json
import os
import re
import stat
import subprocess
import sys
import tempfile
from collections.abc import Callable
from pathlib import Path, PurePosixPath

REFERENCE = "entretien/comptes.json"
TAILLES = ("lignes", "octets")
TYPES = (*TAILLES, "outil")
CLES_DOCUMENT = frozenset({"format", "mesures"})
CLES_MESURE = {
    "lignes": frozenset({"type", "seuil", "fichiers", "sauf", "comptes"}),
    "octets": frozenset({"type", "seuil", "fichiers", "sauf", "comptes"}),
    "outil": frozenset({"type", "comptes", "version", "ignorer"}),
}

Comptes = dict[str, int]
Suivis = dict[str, str]   # chemin → blob, d'après l'index de git

# Séquences CSI (couleurs, curseur) d'une sortie d'outil.
ANSI = re.compile(r"\x1b\[[0-?]*[ -/]*[@-~]")


class Impossible(Exception):
    """Le contrôle n'a pas pu se faire : sortie 2."""


# ── lire et écrire la référence ──────────────────────────────────────────────────────────────────────────────────────

def _comptes_valides(brut: object, ou: str) -> Comptes:
    if not isinstance(brut, dict):
        raise Impossible(f"{ou} : des comptes sont un objet {{chemin: entier}}")
    for chemin, n in brut.items():
        if not isinstance(chemin, str) or isinstance(n, bool) or not isinstance(n, int) or n < 0:
            raise Impossible(f"{ou} : compte invalide pour {chemin!r}")
    return {c: n for c, n in brut.items() if n > 0}


def _motifs_valides(nom: str, m: dict, cle: str, *, non_vide: bool) -> None:
    valeur = m.get(cle)
    if not isinstance(valeur, list) or not all(isinstance(x, str) for x in valeur):
        raise Impossible(f"mesure {nom} : `{cle}` est une liste de motifs")
    if non_vide and (not valeur or not all(valeur)):
        raise Impossible(f"mesure {nom} : `{cle}` est une liste non vide de motifs non vides")


def _mesure_valide(nom: str, m: object) -> None:
    if not isinstance(m, dict) or m.get("type") not in TYPES:
        raise Impossible(f"mesure {nom} : `type` attendu parmi {', '.join(TYPES)}")
    inconnues = sorted(set(m) - CLES_MESURE[m["type"]])
    if inconnues:
        raise Impossible(f"mesure {nom} : clé inconnue `{inconnues[0]}` (admises : {', '.join(sorted(CLES_MESURE[m['type']]))})")
    if m["type"] in TAILLES:
        seuil = m.get("seuil")
        if isinstance(seuil, bool) or not isinstance(seuil, int) or seuil < 0:
            raise Impossible(f"mesure {nom} : `seuil` est un entier >= 0")
        _motifs_valides(nom, m, "fichiers", non_vide=True)
        if "sauf" in m:
            _motifs_valides(nom, m, "sauf", non_vide=False)
    else:
        if "version" in m and not (isinstance(m["version"], str) and m["version"]):
            raise Impossible(f"mesure {nom} : `version` est une chaîne non vide")
        if "ignorer" in m:
            _motifs_valides(nom, m, "ignorer", non_vide=False)


def lire_reference(chemin: Path) -> dict:
    """La référence, validée. Les comptes nuls sont retirés ; une mesure sans `comptes` garde `None` (relevé à faire)."""
    try:
        doc = json.loads(chemin.read_text(encoding="utf-8"))
    except (OSError, ValueError) as e:
        raise Impossible(f"référence illisible ({chemin}) : {e}") from e
    if not isinstance(doc, dict) or isinstance(doc.get("format"), bool) or doc.get("format") != 1 \
            or not isinstance(doc.get("mesures"), dict):
        raise Impossible(f'{chemin} : attendu {{"format": 1, "mesures": {{…}}}}')
    inconnues = sorted(set(doc) - CLES_DOCUMENT)
    if inconnues:
        raise Impossible(f"{chemin} : clé inconnue `{inconnues[0]}` (admises : {', '.join(sorted(CLES_DOCUMENT))})")
    for nom, m in doc["mesures"].items():
        _mesure_valide(nom, m)
        m["comptes"] = None if m.get("comptes") is None else _comptes_valides(m["comptes"], f"mesure {nom}")
    return doc


def ecrire_reference(chemin: Path, doc: dict) -> None:
    """Écrit la référence d'un bloc : fichier temporaire du même dossier, puis `os.replace`. Jamais de fichier tronqué."""
    try:
        donnees = (json.dumps(doc, indent=1, sort_keys=True, ensure_ascii=False) + "\n").encode("utf-8")
    except UnicodeEncodeError as e:
        raise Impossible(f"la référence ne peut pas être écrite : un nom de fichier n'est pas de l'UTF-8 ({e})") from e
    tmp = None
    try:
        chemin.parent.mkdir(parents=True, exist_ok=True)
        fd, tmp = tempfile.mkstemp(dir=chemin.parent, prefix=".comptes-")
        with os.fdopen(fd, "wb") as f:
            f.write(donnees)
            f.flush()
            os.fsync(f.fileno())
        os.chmod(tmp, stat.S_IMODE(chemin.stat().st_mode) if chemin.exists() else 0o644)
        os.replace(tmp, chemin)
    except OSError as e:
        if tmp is not None:
            with contextlib.suppress(OSError):
                os.unlink(tmp)
        raise Impossible(f"la référence ne peut pas être écrite ({chemin}) : {e}") from e


# ── mesurer ──────────────────────────────────────────────────────────────────────────────────────────────────────────

def _git(racine: Path, *args: str) -> bytes:
    try:
        return subprocess.run(["git", "-C", str(racine), *args], capture_output=True, check=True, timeout=120).stdout
    except (OSError, subprocess.SubprocessError) as e:
        raise Impossible(f"git {args[0]} a échoué dans {racine} : {e}") from e


def _arbre(sortie: bytes, colonne: int) -> Suivis:
    """Chemin → blob d'une sortie `-z` de git (« méta<TAB>chemin »), le blob étant le champ `colonne` de la méta."""
    arbre = {}
    for entree in sortie.decode("utf-8", "surrogateescape").split("\0"):
        meta, _, chemin = entree.partition("\t")
        if chemin:
            arbre[chemin] = meta.split()[colonne]
    return arbre


def fichiers_suivis(racine: Path) -> Suivis:
    """Les fichiers de l'index de git (« mode blob étape »), avec leur blob. « Suivi » veut dire présent ici, même absent de la copie de travail."""
    return _arbre(_git(racine, "ls-files", "-s", "-z"), 1)


def lire_principale(racine: Path, ref_git: str, base: Path, chemin_ref: Path) -> tuple[dict, Suivis]:
    """La référence de la branche principale (le fichier `--base`, qui doit être celle de `ref_git`) et l'arbre de `ref_git`
    (« mode type blob »). Rien de ce qui manque ne coupe la garde : tout sort en 2."""
    if not base.is_file():
        raise Impossible(f"--base {base} : fichier absent ; sans la référence de la branche principale la garde ne peut rien juger")
    doc = lire_reference(base)
    try:
        _git(racine, "rev-parse", "--verify", "--quiet", f"{ref_git}^{{commit}}")
    except Impossible as e:
        raise Impossible(f"--branche-principale {ref_git} ne se résout pas en commit ({e})") from e
    try:
        relatif = chemin_ref.resolve().relative_to(racine).as_posix()
    except ValueError as e:
        raise Impossible(f"la référence {chemin_ref} est hors de la racine {racine} : la garde ne peut pas la lire dans {ref_git}") from e
    try:
        de_la_principale = _git(racine, "show", f"{ref_git}:./{relatif}")
    except Impossible as e:
        raise Impossible(f"{ref_git} n'a pas de référence ({relatif}) ; le job ne donne --base que si la branche principale en a une ({e})") from e
    if de_la_principale != base.read_bytes():
        raise Impossible(f"--base {base} n'est pas la référence de {ref_git} ({relatif}) : le job la tire de la branche principale, pas de la branche")
    return doc, _arbre(_git(racine, "ls-tree", "-r", "-z", ref_git), 2)


def _repond(chemin: str, motifs: list[str]) -> bool:
    nom = PurePosixPath(chemin).name
    return any(fnmatch.fnmatchcase(chemin, m) or fnmatch.fnmatchcase(nom, m) for m in motifs)


def _hors_mesure(chemin: str, mesure: dict) -> bool:
    """Une mesure de taille ne compte pas ce chemin (hors de `fichiers`, ou dans `sauf`) ; une mesure d'outil les compte tous."""
    return mesure["type"] in TAILLES and (not _repond(chemin, mesure["fichiers"]) or _repond(chemin, mesure.get("sauf", [])))


def _taille(data: bytes, mesure: dict) -> int:
    return len(data) if mesure["type"] == "octets" else data.count(b"\n") + (1 if data and not data.endswith(b"\n") else 0)


def mesurer_tailles(racine: Path, mesure: dict, suivis: Suivis) -> Comptes:
    """La taille (lignes ou octets) des fichiers de la mesure qui dépassent son seuil."""
    comptes: Comptes = {}
    for chemin in suivis:
        if _hors_mesure(chemin, mesure):
            continue
        try:
            chemin.encode("utf-8")
        except UnicodeEncodeError as e:   # ne s'écrirait pas dans la référence ; l'ignorer ouvrirait un contournement
            raise Impossible(f"{chemin!r} : nom de fichier non UTF-8 ; le cliquet ne peut pas l'écrire dans la référence") from e
        f = racine / chemin
        if f.is_symlink() or not f.is_file():   # supprimé dans la copie de travail, ou lien : rien à compter
            continue
        try:
            data = f.read_bytes()
        except OSError as e:
            raise Impossible(f"{chemin} : fichier illisible : {e}") from e
        n = _taille(data, mesure)
        if n > mesure["seuil"]:
            comptes[chemin] = n
    return comptes


def taille_sur_la_principale(racine: Path, principale: Suivis, mesure: dict, chemin: str) -> int:
    """Le compte, sur la branche principale, d'un fichier que sa référence porte, même sous le seuil : l'entrée peut être au-dessus
    du fichier (baisse non resserrée), et ce mou n'est pas une baisse. Ce qui n'est pas un blob lisible (un sous-module) vaut 0 :
    aucune baisse, donc un refus du découpage, jamais un faux vert."""
    try:
        return _taille(_git(racine, "cat-file", "blob", principale[chemin]), mesure)
    except Impossible:
        return 0


def _chemin_de_la_ligne(ligne: str, suivis: Suivis) -> str | None:
    """Le plus long préfixe de la ligne qui est un fichier suivi suivi de « : » (un fichier `c:d.sh` garde ses fautes)."""
    candidats = [ligne[:i] for i, c in enumerate(ligne) if c == ":" and ligne[:i] in suivis]
    return max(candidats, key=len) if candidats else None


def lire_sortie_outil(fichier: Path, racine: Path, suivis: Suivis, ignorer: list[str]) -> Comptes:
    """Une faute par ligne « chemin:… » (la forme de la plupart des outils), les couleurs retirées. Les lignes vides et celles
    que la mesure déclare dans `ignorer` (bannière, total, note) ne comptent pas ; toute autre ligne doit désigner un fichier
    suivi, sinon le contrôle sort en 2 : un chemin qu'on ne reconnaît pas ne doit pas ressembler à un outil sans faute."""
    try:
        lignes = fichier.read_text(encoding="utf-8", errors="replace").splitlines()
    except OSError as e:
        raise Impossible(f"sortie d'outil illisible ({fichier}) : {e}") from e
    comptes: Comptes = {}
    inconnues: list[str] = []
    prefixe = re.compile("^(?:" + re.escape(str(racine.resolve()) + "/") + ")?(?:\\./)?")   # `racine/` absolu, puis `./`
    for brute in lignes:
        ligne = ANSI.sub("", brute)
        if not ligne.strip() or any(fnmatch.fnmatchcase(ligne, m) for m in ignorer):
            continue
        ligne = prefixe.sub("", ligne)
        chemin = _chemin_de_la_ligne(ligne, suivis)
        if chemin is None:
            inconnues.append(ligne)
        else:
            comptes[chemin] = comptes.get(chemin, 0) + 1
    if inconnues:
        raise Impossible(f"sortie d'outil {fichier} : {len(inconnues)} ligne(s) ne désignent aucun fichier suivi, la première : {inconnues[0]!r} ; "
                         "une bannière ou un total se déclare dans `ignorer` de la mesure, un chemin relatif à un sous-dossier se corrige en lançant l'outil depuis la racine")
    return comptes


def lire_comptes(fichier: Path, suivis: Suivis) -> Comptes:
    """Des comptes déjà faits `{chemin: entier}` ; chaque chemin, nul compris, est un fichier suivi."""
    try:
        brut = json.loads(fichier.read_text(encoding="utf-8"))
        comptes = _comptes_valides(brut, str(fichier))
    except (OSError, ValueError) as e:
        raise Impossible(f"comptes illisibles ({fichier}) : {e}") from e
    for chemin in brut:
        if chemin not in suivis:
            raise Impossible(f"comptes {fichier} : {chemin} n'est pas un fichier suivi (un compte qui n'est pas par fichier se range sous le fichier qui le porte)")
    return comptes


# ── comparer ─────────────────────────────────────────────────────────────────────────────────────────────────────────

def comparer(nom: str, attendu: Comptes, mesure: Comptes, suivis: Suivis) -> tuple[list[str], list[str], list[str]]:
    """(ce qui monte, ce qui baisse, les entrées périmées), en phrases. Une entrée dont le fichier n'est plus suivi échoue :
    tolérée, elle servirait de crédit à n'importe quel fichier."""
    montent, baissent, perimees = [], [], []
    for chemin in sorted(set(attendu) | set(mesure)):
        a, m = attendu.get(chemin, 0), mesure.get(chemin, 0)
        if chemin not in suivis:
            perimees.append(f"{nom} : {chemin} : le fichier n'est plus suivi")
        elif m > a:
            montent.append(f"{nom} : {chemin} : {a} → {m}" if a else f"{nom} : {chemin} : {m}, fichier absent des comptes")
        elif m < a:
            baissent.append(f"{nom} : {chemin} : {a} → {m}")
    return montent, baissent, perimees


def _definition(m: dict) -> dict:
    return {k: v for k, v in m.items() if k != "comptes"}


ORDINAIRE = "ne se modifie que dans une MR d'entretien"


def _refus_definition(nom: str, b: dict, r: dict, entretien: bool) -> list[str]:
    """Les changements de définition refusés. En entretien elle ne change que dans le sens qui resserre, vérifié lettre pour
    lettre (un motif « plus large » qui n'est pas littéralement le même est refusé) ; `version` est libre."""
    if _definition(b) == _definition(r):
        return []
    if not entretien:
        return [f"{nom} : la définition d'une mesure {ORDINAIRE}"]
    if b["type"] != r["type"]:
        return [f"{nom} : le type change ({b['type']} → {r['type']}) : jamais"]
    refus = []
    if b["type"] in TAILLES:
        if r["seuil"] > b["seuil"]:
            refus.append(f"{nom} : le seuil monte ({b['seuil']} → {r['seuil']}) : jamais")
        refus += [f"{nom} : le motif de `fichiers` {p!r} est retiré : jamais" for p in b["fichiers"] if p not in r["fichiers"]]
    cle = "sauf" if b["type"] in TAILLES else "ignorer"
    refus += [f"{nom} : le motif de `{cle}` {p!r} est ajouté : jamais" for p in r.get(cle, []) if p not in b.get(cle, [])]
    return refus


def _borne(nom: str, chemin: str, n: int, mesures: dict[str, Comptes]) -> list[str]:
    """Une entrée neuve vaut au plus le compte mesuré maintenant : une valeur plus haute écrite à la main serait un crédit."""
    m = mesures.get(nom, {}).get(chemin, 0)
    return [f"{nom} : {chemin} : entrée neuve au-dessus du compte mesuré ({n} > {m}) : jamais"] if n > m else []


def _refus_entree_neuve(nom: str, mesure: dict, chemin: str, n: int, entretien: bool, origines: Comptes, principale: Suivis,
                        suivis: Suivis, mesures: dict[str, Comptes], neufs: Comptes | None) -> list[str]:
    """Une entrée neuve est admise comme déplacement (l'entrée d'une origine suivie sur la principale et supprimée de la branche,
    de même compte, vers une cible suivie qui n'était pas sur la principale et que la mesure compte), ou, en entretien,
    comme entrée d'un fichier que la MR ne modifie pas, au plus à son compte mesuré, ou comme morceau d'un découpage (un
    fichier neuf d'une mesure de taille : `neufs` existe alors, et reçoit l'entrée pour `_refus_decoupage`). `origines` perd
    l'origine qu'un déplacement utilise."""
    origine = next((c for c in sorted(origines) if origines[c] == n), None)
    if origine is not None and chemin in suivis and chemin not in principale:
        if not _hors_mesure(chemin, mesure):
            del origines[origine]
            return []
        return [f"{nom} : {chemin} : entrée neuve : la cible est hors des motifs de la mesure, le fichier y sortirait du cliquet"]
    # Un fichier neuf (suivi, absent de la principale) : ses bornes se jugent avec celles des autres morceaux ; ici, au plus son compte mesuré.
    if neufs is not None and chemin in suivis and chemin not in principale:
        neufs[chemin] = n
        return _borne(nom, chemin, n, mesures)
    if not entretien:
        if chemin in principale:
            quoi = "la cible existait déjà sur la branche principale"
        elif chemin not in suivis:
            quoi = "la cible n'est pas suivie"
        else:
            quoi = "aucune origine : un déplacement reprend, à compte égal, l'entrée d'un fichier suivi par la principale et supprimé de la branche"
    elif chemin not in suivis:
        quoi = "la cible n'est pas suivie"
    elif suivis[chemin] != principale.get(chemin):
        quoi = "fichier neuf ou modifié par cette MR"
    else:
        return _borne(nom, chemin, n, mesures)
    return [f"{nom} : {chemin} : entrée neuve : {quoi}"]


def _refus_decoupage(nom: str, neufs: Comptes, cb: Comptes, cr: Comptes, principale: Suivis, deplacees: set[str],
                     reel: Callable[[str], int]) -> list[str]:
    """En entretien, l'entrée d'un fichier neuf d'une mesure de taille (un morceau d'un découpage) vaut au plus la plus grande
    baisse d'un fichier de la mesure, la somme des morceaux au plus la somme des baisses, et le total de la mesure ne monte pas.
    La baisse d'un fichier part de son compte sur la principale (`reel`) quand l'entrée de la principale est au-dessus : un mou
    non resserré ne fonde rien, pas même un second morceau. Une entrée périmée de la principale (aucun fichier ne la porte) et
    l'origine d'un déplacement (sa cible a déjà son entrée) ne sont pas non plus des baisses : l'une serait un crédit."""
    reelles = {c: n for c, n in cb.items() if c in principale}
    baisses = sorted(((b, c) for c, n in reelles.items() if c not in deplacees and (b := min(n, reel(c)) - cr.get(c, 0)) > 0),
                     key=lambda baisse: (-baisse[0], baisse[1]))
    refus = []
    for chemin, n in sorted(neufs.items()):
        if not baisses:
            refus.append(f"{nom} : {chemin} : entrée neuve d'un fichier neuf : aucune baisse dans la mesure, un fichier neuf naît sous le seuil")
        elif n > baisses[0][0]:
            refus.append(f"{nom} : {chemin} : entrée neuve d'un fichier neuf au-dessus de la plus grande baisse de la mesure "
                         f"({n} > {baisses[0][0]}, {baisses[0][1]}) : découper davantage")
    morceaux, somme = sum(neufs.values()), sum(b for b, _ in baisses)
    if baisses and morceaux > somme:
        refus.append(f"{nom} : découpage : les morceaux ({morceaux}) dépassent la somme des baisses de la mesure ({somme}) : sortir moins d'un fichier neuf")
    if sum(cr.values()) > sum(reelles.values()):
        refus.append(f"{nom} : découpage : le total de la mesure monte ({sum(reelles.values())} → {sum(cr.values())}) : sortir un morceau de plus sous le seuil")
    return refus


def _refus_comptes(nom: str, mesure: dict, cb: Comptes, cr: Comptes, entretien: bool, principale: Suivis, suivis: Suivis,
                   mesures: dict[str, Comptes], reel: Callable[[dict, str], int]) -> list[str]:
    refus = []
    for chemin in sorted(set(cb) & set(cr)):
        if cr[chemin] > cb[chemin]:
            refus.append(f"{nom} : {chemin} : le compte de la référence monte ({cb[chemin]} → {cr[chemin]}) : jamais")
        elif cr[chemin] < cb[chemin] and not entretien:
            refus.append(f"{nom} : {chemin} : une baisse de la référence {ORDINAIRE}")
    origines = {c: n for c, n in cb.items() if c not in cr and c in principale and c not in suivis}
    avant = set(origines)
    neufs: Comptes | None = {} if entretien and mesure["type"] in TAILLES else None
    for chemin in sorted(set(cr) - set(cb)):
        refus += _refus_entree_neuve(nom, mesure, chemin, cr[chemin], entretien, origines, principale, suivis, mesures, neufs)
    if neufs:
        refus += _refus_decoupage(nom, neufs, cb, cr, principale, avant - set(origines), lambda c: reel(mesure, c))
    for chemin in sorted(set(cb) - set(cr)):
        if not entretien and chemin in suivis:
            refus.append(f"{nom} : {chemin} : entrée retirée d'un fichier encore suivi : seulement en MR d'entretien")
        elif not entretien and (nouveau := _renomme_en(chemin, cr, principale, suivis)):
            refus.append(f"{nom} : {chemin} : entrée retirée d'un fichier renommé en {nouveau} : `--deplacer` si la mesure compte la cible, sinon une MR d'entretien")
    return refus


def _renomme_en(chemin: str, cr: Comptes, principale: Suivis, suivis: Suivis) -> str | None:
    """Le chemin sans entrée où le contenu qu'avait `chemin` sur la principale réapparaît sur la branche (`git mv` sans
    modification, y compris sur un chemin qui existait) : retirer l'entrée sortirait le fichier de la mesure. Si un de ces
    chemins porte une entrée, c'est un déplacement, que la garde a déjà jugé. Un renommage modifié ne se reconnaît pas
    (README, limites)."""
    blob = principale.get(chemin)
    nouveaux = [c for c in sorted(suivis) if blob is not None and suivis[c] == blob and principale.get(c) != blob]
    return None if any(c in cr for c in nouveaux) else next(iter(nouveaux), None)


def garder(base: dict, ref: dict, entretien: bool, principale: Suivis, suivis: Suivis, mesures: dict[str, Comptes],
           reel: Callable[[dict, str], int]) -> list[str]:
    """Ce que la référence de la branche n'a pas le droit d'être, comparée à celle de la branche principale. `principale` et
    `suivis` sont les arbres git (chemin → blob) de la principale et de la branche ; `mesures`, les comptes mesurés maintenant ;
    `reel(mesure, chemin)`, le compte d'un fichier sur la principale (`taille_sur_la_principale`, lu au seul découpage)."""
    refus: list[str] = []
    for nom in sorted(set(base["mesures"]) | set(ref["mesures"])):
        b, r = base["mesures"].get(nom), ref["mesures"].get(nom)
        if r is None:
            refus.append(f"{nom} : une mesure retirée : jamais")
        elif b is None:   # absente de la principale : nouvelle, elle ne fait qu'ajouter des contraintes
            if not entretien:
                refus.append(f"{nom} : une mesure ajoutée {ORDINAIRE}")
            for chemin, n in sorted((r["comptes"] or {}).items()):
                refus += _borne(nom, chemin, n, mesures)
        else:
            refus += _refus_definition(nom, b, r, entretien)
            if b["comptes"] is not None and r["comptes"] is None:
                refus.append(f"{nom} : une mesure relevée ne revient pas « sans relevé » : jamais")
            refus += _refus_comptes(nom, r, b["comptes"] or {}, r["comptes"] or {}, entretien, principale, suivis, mesures, reel)
    return refus


def deplacer(doc: dict, suivis: Suivis, ancien: str, nouveau: str) -> int:
    """Reporte les comptes d'`ancien` sur `nouveau`, sans les changer. Rend le nombre de mesures touchées."""
    if ancien in suivis:
        raise Impossible(f"{ancien} est encore suivi : ce serait une copie, pas un déplacement")
    if nouveau not in suivis:
        raise Impossible(f"{nouveau} n'est pas suivi")
    touchees = 0
    for nom, m in doc["mesures"].items():
        comptes = m["comptes"] or {}
        if ancien in comptes:
            if _hors_mesure(nouveau, m):
                raise Impossible(f"{nom} : {nouveau} est hors des motifs de la mesure : le fichier y sortirait du cliquet")
            if nouveau in comptes:
                raise Impossible(f"{nom} : {nouveau} a déjà ses comptes")
            comptes[nouveau] = comptes.pop(ancien)
            touchees += 1
    if not touchees:
        raise Impossible(f"{ancien} n'a de compte dans aucune mesure")
    return touchees


# ── le contrôle ──────────────────────────────────────────────────────────────────────────────────────────────────────

def _paires(valeurs: list[str], option: str, attendu: str = "FICHIER") -> dict[str, str]:
    paires = {}
    for v in valeurs:
        nom, sep, valeur = v.partition("=")
        if not sep or not nom or not valeur or nom in paires:
            raise Impossible(f"{option} attend NOM={attendu}, une fois par mesure ({v!r})")
        paires[nom] = valeur
    return paires


def _combinaisons(a: argparse.Namespace) -> None:
    """La garde se donne en entier ou pas du tout ; ce qui écrit la référence ne se combine pas avec elle."""
    if (a.base is None) != (a.branche_principale is None):
        raise Impossible("la garde demande --base et --branche-principale ensemble")
    if a.ecrire and a.deplacer or (a.ecrire or a.deplacer) and (a.base is not None or a.entretien):
        raise Impossible("--ecrire et --deplacer écrivent la référence : ils ne se combinent ni entre eux ni avec la garde (--base, --branche-principale, --entretien)")
    if a.entretien and a.base is None:
        raise Impossible("--entretien demande la garde (--base et --branche-principale) : sans elle il ne change rien")


def controler(a: argparse.Namespace) -> int:
    _combinaisons(a)
    racine = a.racine.resolve()
    chemin_ref = a.reference if a.reference.is_absolute() else racine / a.reference
    sorties = {nom: Path(f) for nom, f in _paires(a.sortie_outil, "--sortie-outil").items()}
    faits = {nom: Path(f) for nom, f in _paires(a.comptes, "--comptes").items()}
    versions = _paires(a.version_outil, "--version-outil", "VERSION")
    if set(sorties) & set(faits):
        raise Impossible("une mesure d'outil vient de --sortie-outil OU de --comptes, pas des deux")
    for nom in versions:
        if nom not in sorties and nom not in faits:
            raise Impossible(f"--version-outil {nom} : pas une mesure d'outil fournie par --sortie-outil ou --comptes")
    doc = lire_reference(chemin_ref) if chemin_ref.exists() else None
    if doc is None:
        if not a.ecrire:
            raise Impossible(f"pas de référence ({chemin_ref}) : l'écrire avec ses mesures, puis --ecrire (README)")
        doc = {"format": 1, "mesures": {}}

    suivis = fichiers_suivis(racine)
    if a.deplacer:
        n = deplacer(doc, suivis, *a.deplacer)
        ecrire_reference(chemin_ref, doc)
        print(f"cliquet : {a.deplacer[0]} → {a.deplacer[1]}, {n} mesure(s) ; comptes inchangés")
        return 0

    base, principale = lire_principale(racine, a.branche_principale, a.base, chemin_ref) if a.base is not None else (None, {})
    mesures: dict[str, Comptes] = {}
    for nom, m in doc["mesures"].items():
        if m["type"] in TAILLES:
            mesures[nom] = mesurer_tailles(racine, m, suivis)
        elif nom not in sorties and nom not in faits:
            raise Impossible(f"mesure d'outil {nom} : ni --sortie-outil ni --comptes ; un outil qui n'a pas tourné n'est pas un outil sans faute")
    for nom, fichier in {**sorties, **faits}.items():
        if nom not in doc["mesures"]:
            if not a.ecrire:
                raise Impossible(f"mesure {nom} absente de la référence : --ecrire l'y ajoute (MR d'entretien)")
            doc["mesures"][nom] = {"type": "outil", "comptes": None}
        elif doc["mesures"][nom]["type"] != "outil":
            raise Impossible(f"mesure {nom} : c'est une taille, le script la mesure lui-même")
        if nom in sorties:
            mesures[nom] = lire_sortie_outil(fichier, racine, suivis, doc["mesures"][nom].get("ignorer", []))
        else:
            mesures[nom] = lire_comptes(fichier, suivis)
    # Mesuré d'abord, gardé ensuite : la garde juge les entrées neuves contre les comptes mesurés, et son refus passe avant tout verdict.
    refus = garder(base, doc, a.entretien, principale, suivis, mesures, lambda m, c: taille_sur_la_principale(racine, principale, m, c)) if base is not None else []
    if refus:
        for ligne in refus:
            print(f"REFUS   {ligne}")
        print(f"cliquet : {len(refus)} refus de la garde ; aucune hausse ni baisse n'est dite contre une référence refusée. Corrige la référence ; elle ne se relève pas.")
        return 1

    for nom, version in sorted(versions.items()):
        ancienne = doc["mesures"][nom].get("version")
        if ancienne != version:
            print(f"version  {nom} : {ancienne or 'non relevée'} → {version}")
        if a.ecrire:
            doc["mesures"][nom]["version"] = version

    montent, baissent, perimees, a_relever = [], [], [], []
    for nom in sorted(mesures):
        attendu = doc["mesures"][nom]["comptes"]
        if attendu is None:
            a_relever.append(nom)
            continue
        m, b, per = comparer(nom, attendu, mesures[nom], suivis)
        montent += m
        baissent += b
        perimees += per
    if a_relever and not a.ecrire:
        raise Impossible(f"mesure(s) sans relevé initial : {', '.join(a_relever)} ; --ecrire le fait (MR d'entretien)")

    for ligne in montent:
        print(f"MONTE   {ligne}")
    for ligne in perimees:
        print(f"retirée {ligne}" if a.ecrire else f"PÉRIMÉE {ligne} ; retirer l'entrée (permis en MR ordinaire)")
    for ligne in baissent:
        print(f"baisse  {ligne}")

    if a.ecrire:
        if montent:
            print("cliquet : rien n'est écrit, --ecrire ne fait que resserrer : corrige ce qui monte.")
            return 1
        for nom, comptes in mesures.items():
            doc["mesures"][nom]["comptes"] = comptes
        ecrire_reference(chemin_ref, doc)
        print(f"cliquet : référence écrite ({chemin_ref}), {len(mesures)} mesure(s), {len(baissent) + len(perimees)} compte(s) resserré(s), relevé initial : {', '.join(a_relever) or 'aucun'}")
        return 0
    if montent or perimees:
        print(f"cliquet : {len(montent)} compte(s) qui montent, {len(perimees)} entrée(s) périmée(s). Découpe ou corrige ; la référence ne se relève pas.")
        return 1
    suite = f" ; {len(baissent)} baisse(s) à resserrer par une MR d'entretien (--ecrire)" if baissent else ""
    print(f"cliquet : rien ne monte ({len(mesures)} mesure(s)){suite}")
    return 0


def main(argv: list[str] | None = None) -> int:
    p = argparse.ArgumentParser(description="Cliquet d'entretien : par fichier, les comptes ne montent pas.")
    p.add_argument("--racine", type=Path, default=Path.cwd(), help="racine du dépôt (défaut : le dossier courant)")
    p.add_argument("--reference", type=Path, default=Path(REFERENCE), help=f"le fichier de comptes versionné (défaut : {REFERENCE})")
    p.add_argument("--sortie-outil", action="append", default=[], metavar="NOM=FICHIER", help="la sortie d'un outil, une faute par ligne « chemin:… »")
    p.add_argument("--comptes", action="append", default=[], metavar="NOM=FICHIER.json", help='des comptes déjà faits : {"chemin": entier}')
    p.add_argument("--version-outil", action="append", default=[], metavar="NOM=VERSION", help="la version de l'outil qui a compté NOM : écrite par --ecrire, dite quand elle change")
    p.add_argument("--base", type=Path, help="la référence de la branche principale, tirée de REF (git show) : active la garde, avec --branche-principale")
    p.add_argument("--branche-principale", metavar="REF", help="la référence git de la branche principale (ex. origin/main), dont la garde lit l'arbre ; avec --base")
    p.add_argument("--entretien", action="store_true", help="la MR est une MR d'entretien : la référence peut baisser")
    p.add_argument("--ecrire", action="store_true", help="resserre la référence sur les comptes mesurés")
    p.add_argument("--deplacer", nargs=2, metavar=("ANCIEN", "NOUVEAU"), help="suit un fichier compté qui change de chemin")
    a = p.parse_args(argv)
    try:
        return controler(a)
    except Impossible as e:
        print(f"cliquet : contrôle impossible : {e}", file=sys.stderr)
        return 2
    except Exception as e:   # noqa: BLE001 - filet voulu : un cas imprévu sort en 2 avec son nom, jamais en trace
        print(f"cliquet : erreur inattendue ({type(e).__name__} : {e}) ; à signaler au propriétaire du script", file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
