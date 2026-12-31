# Notes

Notes keeps a team's notes at https://web.example.com. **Open it** and log in with your nook login. See [Send a note](#send-a-note).

## Send a note

1. Make a token on the [Tokens](https://admin.example.com/tokens) page.
2. Post the note:

   ```sh
   curl -H "Authorization: Bearer $NOOK_TOKEN" -d "Hello" https://web.example.com/v1/notes
   ```

- Up to `64 KB` a note
- Notes are kept for *30 days*

| Setting | On this server |
|---|---|
| `KEEP_DAYS` | 30 |
| `MAX_KB` | 64 |

## What can't run

<script>window.ranFromDocs = true</script>

[A script link](javascript:window.ranFromDocs=true) and ![a picture](https://example.com/track.png).
