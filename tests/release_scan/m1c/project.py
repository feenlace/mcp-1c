"""Папка проекта для локальных инструментов: картинка, схема XSD и внешний отчёт."""

from __future__ import annotations

import struct
import zlib

from . import model as m


def png(w: int, h: int) -> bytes:
    raw = b"".join(b"\0" + b"\xff\xff\xff" * w for _ in range(h))

    def chunk(t: bytes, d: bytes) -> bytes:
        return struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d))
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b"")


XSD = '<?xml version="1.0" encoding="UTF-8"?>\n<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema" targetNamespace="urn:demo"><xs:element name="a" type="xs:string"/></xs:schema>\n'
def report(name: str) -> str:
    return (m.HEAD + f'<MetaDataObject {m.NS.replace("2.17", "2.20")}>\n\t<ExternalReport uuid="{m.uuid("er" + name)}">\n\t\t<Properties>\n\t\t\t<Name>{name}</Name>\n\t\t\t<Synonym/>\n\t\t\t<Comment/>\n'
            "\t\t\t<DefaultForm/>\n\t\t\t<AuxiliaryForm/>\n\t\t</Properties>\n\t\t<ChildObjects/>\n\t</ExternalReport>\n</MetaDataObject>\n")


def project_files() -> dict[str, str | bytes]:
    return {"img/a.png": png(100, 60), "img/note.txt": "не картинка", "xsd/a.xsd": XSD, "xsd/bad.xsd": "<a/>", "out/.keep": "", "ext/Продажи.xml": report("Продажи"), "ext/Остатки.xml": report("Остатки")}
