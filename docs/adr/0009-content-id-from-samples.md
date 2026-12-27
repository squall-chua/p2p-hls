# Content ID is a hash of samples, not of the whole file

**Status:** accepted, supersedes [0002](0002-content-id-full-blake3-hash.md)

A Title's Content ID is the BLAKE3 hash of its source file's size and of 16 blocks of 64 KB, spread evenly from the first byte to the last. A file of 1 MB or less is covered whole. Content IDs are remembered by `(path, size, mtime)`.

**Why:**
- Reading every byte is limited by the disk. A Library of 179 videos (113 GB) on a hard disk needed about 15 minutes before all could be watched or seen by others. Samples plus `ffprobe` take about half a second per video on that disk, whatever its size.
- Little depended on the full hash. Streaming, Watch Parties and Catalogs only need an ID that is unique and the same for the same file. The Swarm verifies each Segment against the Host's own hashes (ADR 0005), not against the Content ID.

**Consequences:**
- Two files of the same size that differ only outside the samples count as one Title. Different videos, or encodings of one, differ in size or almost everywhere; what this can miss is a damaged copy of the same file.
- A Content ID no longer proves that a download is intact. `Node.Download` still compares it, which catches a wrong or incomplete file. No UI offers downloads yet; before one does, the Host should send a full hash along, which it can compute while it reads the file to send it.
- An index with the old Content IDs is emptied once and filled again by the next scan. Approvals are kept.
- The number and size of the blocks are part of the format: changing them changes every Content ID.
- The User's own Library lists files that have no Content ID yet as pending. They are read one at a time, newest first, and one the User opens goes next. Other Nodes only see a Title once it has a Content ID.
