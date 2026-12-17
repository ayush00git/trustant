/*
 * Copyright 2025-2026 Nuvolaris Inc
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

// Syntax colours of the Code tab (spec/11-files.md "Syntax colours"): a small
// lexer, not a parser. CodeHighlight.lines(text, path) returns one array of
// [kind, text] tokens per line. The caller inserts them as text nodes, so file
// content never becomes markup. The kinds are the .ct-* classes of
// trustant-ui.css: c comment, s string, k keyword, n number or constant,
// f function, t type, g tag, a attribute or key, '' plain.
const CodeHighlight = (() => {
    const words = (s) => new Set(s.split(' '));
    // Lookaheads and spans that may fail are bounded: every character can start
    // one, and a long line would make the lexer quadratic.
    const STR = /"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'/y;
    const NUM = /(?:0[xXbBoO][\da-fA-F_]+n?|\d[\d_]*(?:\.\d[\d_]*)?(?:[eE][+-]?\d+)?[a-z%]*)/y;
    const WORD = /[A-Za-z_$][\w$]*/y;
    const SLASHES = /\/\/[^\n]*/y;
    const BLOCK = /\/\*[\s\S]*?(?:\*\/|$(?![\s\S]))/y;
    const HASH = /#[^\n]*/y;
    const BACKTICK = /`[^`\\]*(?:\\[\s\S][^`\\]*)*(?:`|$(?![\s\S]))/y;
    const CONSTS = words('true false null undefined None True False nil NaN Infinity TRUE FALSE NULL');

    const C_LIKE = {
        rules: [['c', SLASHES], ['c', BLOCK], ['s', STR]],
        keywords: words('abstract assert break case catch class const continue default defer do else enum extends final finally fn for func foreach go goto if impl implements import in instanceof interface let loop map match mod mut namespace new package private protected pub public range return select static struct super switch this throw throws trait try type typedef union unsafe use using var void volatile where while int long short char float double bool boolean byte string unsigned signed')
    };
    const GO = { ...C_LIKE, rules: [['c', SLASHES], ['c', BLOCK], ['s', STR], ['s', BACKTICK]] };
    const JS = {
        js: true,
        rules: GO.rules,
        keywords: words('abstract any as asserts async await boolean break case catch class const continue debugger declare default delete do else enum export extends finally for from function get if implements import in infer instanceof interface is keyof let namespace new never number object of package private protected public readonly return satisfies set static string super switch symbol this throw try type typeof unknown var void while with yield')
    };
    const PY = {
        rules: [['c', HASH], ['s', /[rbfuRBFU]{0,2}(?:"""[\s\S]*?(?:"""|$(?![\s\S]))|'''[\s\S]*?(?:'''|$(?![\s\S])))/y],
            ['s', /[rbfuRBFU]{1,2}(?:"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*')/y], ['s', STR], ['f', /@[\w.]+/y]],
        keywords: words('and as assert async await break case class continue def del elif else except finally for from global if import in is lambda match nonlocal not or pass raise return self try while with yield')
    };
    const SH = {
        rules: [['c', /#[^\n]*/y, /[\s;(]/], ['s', /"[^"\\]*(?:\\[\s\S][^"\\]*)*"|'[^']*'/y], ['a', /\$(?:\w+|\{[^}\n]{0,200}\}|[@#?$!*-])/y], ['a', /[A-Za-z_]\w*(?==)/y]],
        keywords: words('if then else elif fi for in do done while until case esac function return exit export local readonly set unset source shift break continue trap echo cd FROM RUN COPY ADD ENV ARG WORKDIR EXPOSE CMD ENTRYPOINT USER VOLUME LABEL')
    };
    const YAML = {
        rules: [['c', /#[^\n]*/y, /\s/], ['a', /[\w.$/-]+(?=\s*:(?:\s|$))/y], ['a', /"[^"\n]*"(?=\s*:(?:\s|$))/y], ['s', STR]],
        keywords: new Set()
    };
    const INI = {
        rules: [['c', /[#;][^\n]*/y, /\s/], ['t', /\[[^\]\n]*\]/y, /\n/], ['a', /[\w.-]+(?=\s*=)/y], ['s', STR]],
        keywords: new Set()
    };
    const JSON_LANG = {
        rules: [['c', SLASHES], ['c', BLOCK], ['a', /"(?:\\.|[^"\\\n])*"(?=\s*:)/y], ['s', STR]],
        keywords: new Set()
    };
    const SQL = {
        rules: [['c', /--[^\n]*/y], ['c', BLOCK], ['s', STR]], nocase: true,
        keywords: words('add all alter and as asc begin between by cascade case check column commit constraint create cross database default delete desc distinct drop else end exists foreign from full group having if in index inner insert into is join key left like limit not null offset on or order outer primary references returning right rollback select set table then transaction trigger union unique update using values view when where with')
    };
    const CSS = {
        rules: [['c', BLOCK], ['s', STR], ['k', /@[\w-]+/y], ['n', /#[\da-fA-F]{3,8}\b(?=[^{;}]{0,200}[;}])/y],
            ['a', /[\w-]+(?![\w-])(?=\s{0,20}:[^{};]{0,500}(?:;|\}|$(?![\s\S])))/y], ['t', /[.#][A-Za-z_-][\w-]*/y], ['', /-{0,2}[A-Za-z][\w-]*(?!\w*\()/y]],
        keywords: new Set()
    };
    const MARKDOWN = {
        rules: [['s', /```[\s\S]*?(?:```|$(?![\s\S]))/y], ['k', /#{1,6} [^\n]*/y, /\n/], ['c', /> [^\n]*/y, /\n/], ['s', /`[^`\n]+`/y],
            ['t', /\*\*[^*\n]+\*\*/y], ['f', /!?\[[^\]\n]{0,500}\](?:\([^)\n]{0,1000}\))?/y], ['a', /(?:[-*+]|\d+\.)(?= )/y, /\s/], ['', /[A-Za-z0-9]+/y]],
        keywords: new Set()
    };
    const PLAIN = { rules: [], keywords: new Set(), plain: true };

    const BY_EXT = {
        js: JS, mjs: JS, cjs: JS, jsx: { ...JS, jsx: true }, ts: JS, tsx: { ...JS, jsx: true },
        json: JSON_LANG, jsonc: JSON_LANG, webmanifest: JSON_LANG,
        py: PY, go: GO, java: C_LIKE, c: C_LIKE, h: C_LIKE, cpp: C_LIKE, hpp: C_LIKE, cs: C_LIKE, rs: C_LIKE, php: C_LIKE, swift: C_LIKE, kt: C_LIKE,
        css: CSS, scss: CSS, less: CSS,
        sh: SH, bash: SH, zsh: SH, env: SH, dockerfile: SH, makefile: SH,
        yml: YAML, yaml: YAML, toml: INI, ini: INI, conf: INI, cfg: INI, properties: INI,
        sql: SQL, md: MARKDOWN, markdown: MARKDOWN
    };
    const MARKUP = words('html htm xml svg vue svelte astro');

    function extension(path) {
        const name = path.split('/').pop().toLowerCase();
        if (name.startsWith('.env')) return 'env';
        return name.slice(name.lastIndexOf('.') + 1); // the whole name without a dot
    }

    const matchAt = (re, text, at) => {
        re.lastIndex = at;
        const m = re.exec(text);
        return m && m[0] ? m[0] : '';
    };

    // Lexes text in one language; emit(kind, text) gets every character once.
    function lex(text, lang, emit) {
        let at = 0;
        let last = ''; // last significant character or word, to tell a regex or a JSX tag from an operator
        let inTag = false;
        scan: while (at < text.length) {
            for (const [kind, re, before] of lang.rules) {
                // `before`: what must precede the token, or the start of the text.
                if (before && at > 0 && !before.test(text[at - 1])) continue;
                const found = matchAt(re, text, at);
                if (found) {
                    emit(kind, found);
                    at += found.length;
                    if (kind !== 'c') last = 'x';
                    continue scan;
                }
            }
            const ch = text[at];
            if (lang.plain) { emit('', text.slice(at)); return; }

            if (lang.jsx && ch === '<' && !/[\w$)\]]/.test(text[at - 1] || '')) {
                const tag = matchAt(/<\/?[A-Za-z][\w.:-]*/y, text, at);
                if (tag) { emit('g', tag); at += tag.length; inTag = true; last = 'x'; continue; }
            }
            if (inTag && ch === '>') { emit('g', '>'); at++; inTag = false; last = 'x'; continue; }

            if (lang.js && ch === '/' && (!last || /^(?:[(,=:[!&|?{};+*%~^-]|return|typeof|case|in|of)$/.test(last))) {
                const re = matchAt(/\/(?:\\.|\[(?:\\.|[^\]\\\n]){0,300}\]|[^/\\\n[]){1,500}\/[a-z]*/y, text, at);
                if (re) { emit('s', re); at += re.length; last = 'x'; continue; }
            }

            const word = matchAt(WORD, text, at);
            if (word) {
                const after = text[at + word.length];
                let kind = '';
                if (inTag && (after === '=' || after === ' ' || after === '\n' || after === '>') && last !== '{') kind = 'a';
                else if (text[at - 1] === '.' && text[at - 2] !== '.') kind = after === '(' ? 'f' : '';
                else if (CONSTS.has(word)) kind = 'n';
                else if (lang.keywords.has(lang.nocase ? word.toLowerCase() : word)) kind = 'k';
                else if (after === '(') kind = 'f';
                else if (/^[A-Z]/.test(word) && lang.keywords.size && !lang.nocase) kind = /^[A-Z][A-Z\d_]+$/.test(word) ? 'n' : 't';
                emit(kind, word);
                at += word.length;
                last = kind === 'k' ? word : 'x';
                continue;
            }
            const num = matchAt(NUM, text, at);
            if (num) { emit('n', num); at += num.length; last = 'x'; continue; }

            emit('', ch);
            at++;
            if (!/\s/.test(ch)) last = ch;
        }
    }

    // HTML and its relatives: tags and attributes, with <script> and <style>
    // in their own language.
    function lexMarkup(text, emit) {
        let at = 0;
        const take = (kind, s) => { emit(kind, s); at += s.length; };
        while (at < text.length) {
            const comment = matchAt(/<!--[\s\S]*?(?:-->|$(?![\s\S]))/y, text, at);
            if (comment) { take('c', comment); continue; }
            const doctype = matchAt(/<[!?][^>]*>?/y, text, at);
            if (doctype) { take('c', doctype); continue; }
            const open = matchAt(/<\/?[A-Za-z][\w.:-]*/y, text, at);
            if (!open) {
                const plain = matchAt(/<|[^<&]+|&[#\w]+;|&/y, text, at);
                take(plain.length > 2 && plain[0] === '&' ? 'n' : '', plain);
                continue;
            }
            take('g', open);
            while (at < text.length && text[at] !== '>') {
                const value = matchAt(/"[^"]*"|'[^']*'/y, text, at);
                if (value) { take('s', value); continue; }
                const name = matchAt(/[^\s=>"'/]+/y, text, at);
                if (name) { take('a', name); continue; }
                take('', text[at]);
            }
            if (at < text.length) take('g', '>');
            const raw = /^<(script|style)$/i.exec(open);
            if (raw) {
                const end = text.slice(at).search(new RegExp(`</${raw[1]}`, 'i'));
                const body = end < 0 ? text.slice(at) : text.slice(at, at + end);
                lex(body, raw[1].toLowerCase() === 'style' ? CSS : JS, emit);
                at += body.length;
            }
        }
    }

    // Above this size the text is shown uncoloured, so typing stays fluid.
    const MAX_HIGHLIGHT = 300000;

    function lines(text, path) {
        const out = [[]];
        const emit = (kind, s) => {
            s.split('\n').forEach((part, i) => {
                if (i) out.push([]);
                if (!part) return;
                const line = out[out.length - 1];
                const prev = line[line.length - 1];
                if (prev && prev[0] === kind) prev[1] += part;
                else line.push([kind, part]);
            });
        };
        const ext = extension(path);
        if (text.length > MAX_HIGHLIGHT) lex(text, PLAIN, emit);
        else if (MARKUP.has(ext)) lexMarkup(text, emit);
        else lex(text, BY_EXT[ext] || PLAIN, emit);
        return out;
    }

    return { lines };
})();
