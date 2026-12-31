import { For, Match, Show, Switch, type JSX } from "solid-js";
import { Dynamic } from "solid-js/web";
import { lexer, type Token, type Tokens } from "marked";

// Markdown an app wrote, on the dashboard's own origin. It's built as elements from the parsed text, never as HTML, so
// nothing in it can run: raw HTML shows as text, links go only to web and mail addresses, and images are their alt text.

const SAFE_LINK = /^(https?:\/\/|mailto:|#)/i;
const DEEPEST_HEADING = 6;

// GitHub's ids, so links to a heading in the same text work.
const headingId = (text: string) => text.toLowerCase().replace(/[^\w\s-]/g, "").trim().replace(/\s+/g, "-");

export function Markdown(props: { text: string }) {
  return <Blocks tokens={lexer(props.text)} />;
}

const Blocks = (props: { tokens?: Token[] }) => <For each={props.tokens}>{(token) => <Block token={token} />}</For>;
const Inlines = (props: { tokens?: Token[] }) => <For each={props.tokens}>{(token) => <Inline token={token} />}</For>;

function Block(props: { token: Token }): JSX.Element {
  const token = props.token;
  switch (token.type) {
    case "heading": {
      const { depth, text, tokens } = token as Tokens.Heading;
      // the page's own title is the h1
      return <Dynamic component={`h${Math.min(depth + 1, DEEPEST_HEADING)}`} id={headingId(text)}><Inlines tokens={tokens} /></Dynamic>;
    }
    case "paragraph": return <p><Inlines tokens={token.tokens} /></p>;
    case "code": return <pre class="output">{token.text}</pre>;
    case "blockquote": return <blockquote><Blocks tokens={token.tokens} /></blockquote>;
    case "list": return <List list={token as Tokens.List} />;
    case "table": return <Table table={token as Tokens.Table} />;
    case "hr": return <hr />;
    case "space": case "def": return null;
    default: return <Inline token={token} />;
  }
}

function List(props: { list: Tokens.List }) {
  const items = () => <For each={props.list.items}>{(item) => <li><Blocks tokens={item.tokens} /></li>}</For>;
  return <Show when={props.list.ordered} fallback={<ul>{items()}</ul>}><ol start={props.list.start || undefined}>{items()}</ol></Show>;
}

function Table(props: { table: Tokens.Table }) {
  return (
    <div class="table-wrap">
      <table class="table">
        <thead><tr><For each={props.table.header}>{(cell) => <th><Inlines tokens={cell.tokens} /></th>}</For></tr></thead>
        <tbody><For each={props.table.rows}>{(row) => <tr><For each={row}>{(cell) => <td><Inlines tokens={cell.tokens} /></td>}</For></tr>}</For></tbody>
      </table>
    </div>
  );
}

function Inline(props: { token: Token }) {
  const token = props.token as Tokens.Generic;
  return (
    <Switch fallback={token.tokens ? <Inlines tokens={token.tokens} /> : (token.text ?? token.raw)}>
      <Match when={token.type === "strong"}><strong><Inlines tokens={token.tokens} /></strong></Match>
      <Match when={token.type === "em"}><em><Inlines tokens={token.tokens} /></em></Match>
      <Match when={token.type === "del"}><del><Inlines tokens={token.tokens} /></del></Match>
      <Match when={token.type === "codespan"}><code>{token.text}</code></Match>
      <Match when={token.type === "br"}><br /></Match>
      <Match when={token.type === "link" && SAFE_LINK.test(token.href)}><Link href={token.href}><Inlines tokens={token.tokens} /></Link></Match>
    </Switch>
  );
}

function Link(props: { href: string; children: JSX.Element }) {
  const onThisPage = () => props.href.startsWith("#");
  return <a class="link" href={props.href} target={onThisPage() ? undefined : "_blank"} rel="noopener">{props.children}</a>;
}
