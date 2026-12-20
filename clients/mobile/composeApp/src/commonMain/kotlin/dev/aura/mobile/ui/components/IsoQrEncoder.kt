package dev.aura.mobile.ui.components

internal object IsoQrEncoder {
    private data class VersionEccL(
        val version: Int,
        val totalCodewords: Int,
        val ecPerBlock: Int,
        val blocksGroup1: Int,
        val dataPerBlock1: Int,
        val blocksGroup2: Int,
        val dataPerBlock2: Int,
    ) {
        val dataCodewords: Int get() = blocksGroup1 * dataPerBlock1 + blocksGroup2 * dataPerBlock2
        val moduleCount: Int get() = version * 4 + 17
    }

    private val VERSIONS_ECC_L = listOf(
        VersionEccL(1, 26, 7, 1, 19, 0, 0),
        VersionEccL(2, 44, 10, 1, 34, 0, 0),
        VersionEccL(3, 70, 15, 1, 55, 0, 0),
        VersionEccL(4, 100, 20, 1, 80, 0, 0),
        VersionEccL(5, 134, 26, 1, 108, 0, 0),
        VersionEccL(6, 172, 18, 2, 68, 0, 0),
        VersionEccL(7, 196, 20, 2, 78, 0, 0),
        VersionEccL(8, 242, 24, 2, 97, 0, 0),
        VersionEccL(9, 292, 30, 2, 116, 0, 0),
        VersionEccL(10, 346, 18, 2, 68, 2, 69),
        VersionEccL(11, 404, 20, 4, 81, 0, 0),
        VersionEccL(12, 466, 24, 2, 92, 2, 93),
        VersionEccL(13, 532, 26, 4, 107, 0, 0),
        VersionEccL(14, 581, 30, 3, 115, 1, 116),
        VersionEccL(15, 655, 22, 5, 87, 1, 88),
        VersionEccL(16, 733, 24, 5, 98, 1, 99),
        VersionEccL(17, 815, 28, 1, 107, 5, 108),
        VersionEccL(18, 901, 30, 5, 120, 1, 121),
        VersionEccL(19, 991, 28, 3, 113, 4, 114),
        VersionEccL(20, 1085, 28, 3, 107, 5, 108),
    )

    private val ALIGNMENT_CENTERS: Array<IntArray> = arrayOf(
        intArrayOf(),
        intArrayOf(),
        intArrayOf(6, 18),
        intArrayOf(6, 22),
        intArrayOf(6, 26),
        intArrayOf(6, 30),
        intArrayOf(6, 34),
        intArrayOf(6, 22, 38),
        intArrayOf(6, 24, 42),
        intArrayOf(6, 26, 46),
        intArrayOf(6, 28, 50),
        intArrayOf(6, 30, 54),
        intArrayOf(6, 32, 58),
        intArrayOf(6, 34, 62),
        intArrayOf(6, 26, 46, 66),
        intArrayOf(6, 26, 48, 70),
        intArrayOf(6, 26, 50, 74),
        intArrayOf(6, 30, 54, 78),
        intArrayOf(6, 30, 56, 82),
        intArrayOf(6, 30, 58, 86),
        intArrayOf(6, 34, 62, 90),
    )

    private val GF_EXP = IntArray(512)
    private val GF_LOG = IntArray(256)

    init {
        var x = 1
        for (i in 0 until 255) {
            GF_EXP[i] = x
            GF_LOG[x] = i
            x = x shl 1
            if (x and 0x100 != 0) x = x xor 0x11D
        }
        for (i in 255 until 512) {
            GF_EXP[i] = GF_EXP[i - 255]
        }
    }

    fun encode(content: String, quietZone: Int = 4): QrBitMatrix? {
        if (content.isEmpty()) return null
        val payload = content.encodeToByteArray()
        val versionInfo = VERSIONS_ECC_L.firstOrNull { v ->
            val countBits = if (v.version <= 9) 8 else 16
            val requiredBits = 4 + countBits + payload.size * 8
            requiredBits <= v.dataCodewords * 8
        } ?: return null

        val dataCodewords = encodeDataCodewords(payload, versionInfo)
        val interleaved = interleaveWithEcc(dataCodewords, versionInfo)
        val dim = versionInfo.moduleCount
        val isFunction = BooleanArray(dim * dim)
        val baseModules = BooleanArray(dim * dim)

        placeFunctionPatterns(dim, versionInfo.version, baseModules, isFunction)
        placeDataBits(dim, interleaved, baseModules, isFunction)

        var bestMask = 0
        var bestPenalty = Int.MAX_VALUE
        var bestModules = baseModules

        for (mask in 0 until 8) {
            val candidate = baseModules.copyOf()
            applyMask(dim, mask, candidate, isFunction)
            writeFormatBits(dim, mask, candidate)
            if (versionInfo.version >= 7) {
                writeVersionBits(dim, versionInfo.version, candidate)
            }
            val penalty = computePenalty(dim, candidate)
            if (penalty < bestPenalty) {
                bestPenalty = penalty
                bestMask = mask
                bestModules = candidate
            }
        }
        if (bestMask < 0) return null

        val outDim = dim + quietZone * 2
        val outBits = BooleanArray(outDim * outDim)
        for (y in 0 until dim) {
            for (x in 0 until dim) {
                outBits[(y + quietZone) * outDim + (x + quietZone)] = bestModules[y * dim + x]
            }
        }
        return QrBitMatrix(outDim, outBits)
    }

    private fun encodeDataCodewords(payload: ByteArray, versionInfo: VersionEccL): ByteArray {
        val bits = ArrayList<Boolean>(versionInfo.dataCodewords * 8)
        fun appendBits(value: Int, count: Int) {
            for (i in count - 1 downTo 0) {
                bits.add(((value ushr i) and 1) == 1)
            }
        }
        appendBits(0b0100, 4)
        val countBits = if (versionInfo.version <= 9) 8 else 16
        appendBits(payload.size, countBits)
        for (b in payload) {
            appendBits(b.toInt() and 0xFF, 8)
        }
        val capacityBits = versionInfo.dataCodewords * 8
        val terminator = minOf(4, capacityBits - bits.size)
        repeat(terminator) { bits.add(false) }
        while (bits.size % 8 != 0) bits.add(false)

        val out = ByteArray(versionInfo.dataCodewords)
        var byteIdx = 0
        var i = 0
        while (i < bits.size && byteIdx < out.size) {
            var v = 0
            for (b in 0 until 8) {
                v = (v shl 1) or if (bits[i + b]) 1 else 0
            }
            out[byteIdx++] = v.toByte()
            i += 8
        }
        var padToggle = true
        while (byteIdx < out.size) {
            out[byteIdx++] = (if (padToggle) 0xEC else 0x11).toByte()
            padToggle = !padToggle
        }
        return out
    }

    private fun interleaveWithEcc(data: ByteArray, versionInfo: VersionEccL): ByteArray {
        val generator = rsGenerator(versionInfo.ecPerBlock)
        val dataBlocks = ArrayList<ByteArray>(versionInfo.blocksGroup1 + versionInfo.blocksGroup2)
        val eccBlocks = ArrayList<ByteArray>(versionInfo.blocksGroup1 + versionInfo.blocksGroup2)
        var offset = 0
        repeat(versionInfo.blocksGroup1) {
            val block = data.copyOfRange(offset, offset + versionInfo.dataPerBlock1)
            offset += versionInfo.dataPerBlock1
            dataBlocks.add(block)
            eccBlocks.add(rsRemainder(block, generator))
        }
        repeat(versionInfo.blocksGroup2) {
            val block = data.copyOfRange(offset, offset + versionInfo.dataPerBlock2)
            offset += versionInfo.dataPerBlock2
            dataBlocks.add(block)
            eccBlocks.add(rsRemainder(block, generator))
        }

        val out = ByteArray(versionInfo.totalCodewords)
        var outIdx = 0
        val maxDataLen = maxOf(versionInfo.dataPerBlock1, versionInfo.dataPerBlock2)
        for (i in 0 until maxDataLen) {
            for (block in dataBlocks) {
                if (i < block.size) out[outIdx++] = block[i]
            }
        }
        for (i in 0 until versionInfo.ecPerBlock) {
            for (ecc in eccBlocks) {
                out[outIdx++] = ecc[i]
            }
        }
        return out
    }

    private fun gfMul(a: Int, b: Int): Int {
        if (a == 0 || b == 0) return 0
        return GF_EXP[GF_LOG[a] + GF_LOG[b]]
    }

    private fun rsGenerator(degree: Int): IntArray {
        var poly = intArrayOf(1)
        for (i in 0 until degree) {
            val factor = intArrayOf(1, GF_EXP[i])
            val next = IntArray(poly.size + 1)
            for (a in poly.indices) {
                for (b in factor.indices) {
                    next[a + b] = next[a + b] xor gfMul(poly[a], factor[b])
                }
            }
            poly = next
        }
        return poly
    }

    private fun rsRemainder(data: ByteArray, generator: IntArray): ByteArray {
        val ecLen = generator.size - 1
        val rem = IntArray(ecLen)
        for (b in data) {
            val factor = (b.toInt() and 0xFF) xor rem[0]
            for (i in 0 until ecLen - 1) {
                rem[i] = rem[i + 1]
            }
            rem[ecLen - 1] = 0
            if (factor != 0) {
                for (i in 0 until ecLen) {
                    rem[i] = rem[i] xor gfMul(generator[i + 1], factor)
                }
            }
        }
        return ByteArray(ecLen) { rem[it].toByte() }
    }

    private fun placeFunctionPatterns(
        dim: Int,
        version: Int,
        modules: BooleanArray,
        isFunction: BooleanArray,
    ) {
        fun setFunc(x: Int, y: Int, dark: Boolean) {
            if (x in 0 until dim && y in 0 until dim) {
                modules[y * dim + x] = dark
                isFunction[y * dim + x] = true
            }
        }

        fun drawFinder(cx: Int, cy: Int) {
            for (dy in -4..4) {
                for (dx in -4..4) {
                    val dist = maxOf(kotlin.math.abs(dx), kotlin.math.abs(dy))
                    val dark = dist != 2 && dist != 4
                    setFunc(cx + dx, cy + dy, dark)
                }
            }
        }

        drawFinder(3, 3)
        drawFinder(dim - 4, 3)
        drawFinder(3, dim - 4)

        for (i in 0 until dim) {
            if (!isFunction[6 * dim + i]) setFunc(i, 6, i % 2 == 0)
            if (!isFunction[i * dim + 6]) setFunc(6, i, i % 2 == 0)
        }

        val centers = ALIGNMENT_CENTERS[version]
        for (cy in centers) {
            for (cx in centers) {
                val overlapsFinder = (cx == 6 && cy == 6) ||
                    (cx == 6 && cy == centers.last()) ||
                    (cx == centers.last() && cy == 6)
                if (overlapsFinder) continue
                for (dy in -2..2) {
                    for (dx in -2..2) {
                        val dist = maxOf(kotlin.math.abs(dx), kotlin.math.abs(dy))
                        setFunc(cx + dx, cy + dy, dist != 1)
                    }
                }
            }
        }

        for (i in 0..8) {
            if (i != 6) {
                setFunc(8, i, false)
                setFunc(i, 8, false)
            }
        }
        for (i in 0 until 8) {
            setFunc(dim - 1 - i, 8, false)
            setFunc(8, dim - 1 - i, false)
        }
        setFunc(8, dim - 8, true)

        if (version >= 7) {
            for (i in 0 until 18) {
                val a = dim - 11 + (i % 3)
                val b = i / 3
                setFunc(a, b, false)
                setFunc(b, a, false)
            }
        }
    }

    private fun placeDataBits(
        dim: Int,
        codewords: ByteArray,
        modules: BooleanArray,
        isFunction: BooleanArray,
    ) {
        var bitIdx = 0
        val totalBits = codewords.size * 8
        var upward = true
        var right = dim - 1
        while (right >= 1) {
            if (right == 6) right--
            for (vert in 0 until dim) {
                val y = if (upward) dim - 1 - vert else vert
                for (j in 0..1) {
                    val x = right - j
                    if (!isFunction[y * dim + x]) {
                        val dark = if (bitIdx < totalBits) {
                            val cw = codewords[bitIdx ushr 3].toInt() and 0xFF
                            ((cw ushr (7 - (bitIdx and 7))) and 1) == 1
                        } else {
                            false
                        }
                        modules[y * dim + x] = dark
                        bitIdx++
                    }
                }
            }
            upward = !upward
            right -= 2
        }
    }

    private fun applyMask(
        dim: Int,
        mask: Int,
        modules: BooleanArray,
        isFunction: BooleanArray,
    ) {
        for (y in 0 until dim) {
            for (x in 0 until dim) {
                if (isFunction[y * dim + x]) continue
                val invert = when (mask) {
                    0 -> (x + y) % 2 == 0
                    1 -> y % 2 == 0
                    2 -> x % 3 == 0
                    3 -> (x + y) % 3 == 0
                    4 -> ((y / 2) + (x / 3)) % 2 == 0
                    5 -> (x * y) % 2 + (x * y) % 3 == 0
                    6 -> ((x * y) % 2 + (x * y) % 3) % 2 == 0
                    else -> ((x + y) % 2 + (x * y) % 3) % 2 == 0
                }
                if (invert) {
                    modules[y * dim + x] = !modules[y * dim + x]
                }
            }
        }
    }

    private fun writeFormatBits(dim: Int, mask: Int, modules: BooleanArray) {
        val data = (0b01 shl 3) or mask
        var rem = data
        repeat(10) {
            rem = (rem shl 1) xor (((rem ushr 9) and 1) * 0x537)
        }
        val bits = ((data shl 10) or rem) xor 0x5412

        fun bit(i: Int): Boolean = ((bits ushr i) and 1) == 1

        for (i in 0..5) modules[i * dim + 8] = bit(i)
        modules[7 * dim + 8] = bit(6)
        modules[8 * dim + 8] = bit(7)
        modules[8 * dim + 7] = bit(8)
        for (i in 9..14) modules[8 * dim + (14 - i)] = bit(i)

        for (i in 0..7) modules[8 * dim + (dim - 1 - i)] = bit(i)
        for (i in 8..14) modules[(dim - 15 + i) * dim + 8] = bit(i)
        modules[(dim - 8) * dim + 8] = true
    }

    private fun writeVersionBits(dim: Int, version: Int, modules: BooleanArray) {
        var rem = version
        repeat(12) {
            rem = (rem shl 1) xor (((rem ushr 11) and 1) * 0x1F25)
        }
        val bits = (version shl 12) or rem
        for (i in 0 until 18) {
            val dark = ((bits ushr i) and 1) == 1
            val a = dim - 11 + (i % 3)
            val b = i / 3
            modules[b * dim + a] = dark
            modules[a * dim + b] = dark
        }
    }

    private fun computePenalty(dim: Int, modules: BooleanArray): Int {
        var penalty = 0
        for (y in 0 until dim) {
            var runColor = modules[y * dim]
            var runLen = 1
            for (x in 1 until dim) {
                val cur = modules[y * dim + x]
                if (cur == runColor) {
                    runLen++
                } else {
                    if (runLen >= 5) penalty += 3 + (runLen - 5)
                    runColor = cur
                    runLen = 1
                }
            }
            if (runLen >= 5) penalty += 3 + (runLen - 5)
        }
        for (x in 0 until dim) {
            var runColor = modules[x]
            var runLen = 1
            for (y in 1 until dim) {
                val cur = modules[y * dim + x]
                if (cur == runColor) {
                    runLen++
                } else {
                    if (runLen >= 5) penalty += 3 + (runLen - 5)
                    runColor = cur
                    runLen = 1
                }
            }
            if (runLen >= 5) penalty += 3 + (runLen - 5)
        }
        for (y in 0 until dim - 1) {
            for (x in 0 until dim - 1) {
                val c = modules[y * dim + x]
                if (c == modules[y * dim + x + 1] &&
                    c == modules[(y + 1) * dim + x] &&
                    c == modules[(y + 1) * dim + x + 1]
                ) {
                    penalty += 3
                }
            }
        }
        var darkCount = 0
        for (b in modules) if (b) darkCount++
        val total = dim * dim
        val k = kotlin.math.abs(darkCount * 20 - total * 10) / total
        penalty += k * 10
        return penalty
    }
}
